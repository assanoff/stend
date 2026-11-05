package websocket

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/rest"
	"github.com/centrifugal/centrifuge-go"
	"github.com/golang-jwt/jwt/v5"
)

type Module struct {
	wsURL              string
	tokenSecret        string
	subscriptionSecret string
	connections        map[int]*connectionInstance
	mu                 sync.RWMutex
	ctx                context.Context
	cancel             context.CancelFunc
}

type connectionInstance struct {
	client   *centrifuge.Client
	sub      *centrifuge.Subscription
	userID   int
	channel  string
	messages []Message
	mu       sync.RWMutex
}

type Message struct {
	Channel   string    `json:"channel"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

type connectRequest struct {
	UserID  int    `json:"user_id"`
	Channel string `json:"channel"`
}

func newModule(wsURL, tokenSecret, subscriptionSecret string) (*Module, error) {
	ctx, cancel := context.WithCancel(context.Background())

	module := &Module{
		wsURL:              wsURL,
		tokenSecret:        tokenSecret,
		subscriptionSecret: subscriptionSecret,
		connections:        make(map[int]*connectionInstance),
		ctx:                ctx,
		cancel:             cancel,
	}

	slog.Info("WebSocket module initialized successfully")
	return module, nil
}

func (m *Module) Close() error {
	m.cancel()

	m.mu.Lock()
	defer m.mu.Unlock()

	for userID, conn := range m.connections {
		if conn.client != nil {
			conn.client.Close()
			slog.Info("WebSocket connection closed", "user_id", userID)
		}
	}

	return nil
}

func (m *Module) connectHandler(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "invalid request"}, http.StatusBadRequest))
		return
	}

	if req.UserID <= 0 {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user_id must be positive"}, http.StatusBadRequest))
		return
	}

	if req.Channel == "" {
		req.Channel = fmt.Sprintf("user#%d", req.UserID)
	}

	m.mu.Lock()
	if _, exists := m.connections[req.UserID]; exists {
		m.mu.Unlock()
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user already connected"}, http.StatusConflict))
		return
	}
	m.mu.Unlock()

	user := fmt.Sprintf("user#%d", req.UserID)
	connToken, err := newConnToken(user, m.tokenSecret, 0)
	if err != nil {
		slog.Error("Failed to create connection token", "error", err)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "failed to create token"}, http.StatusInternalServerError))
		return
	}

	client := centrifuge.NewJsonClient(m.wsURL, centrifuge.Config{Token: connToken})

	if err := client.Connect(); err != nil {
		slog.Error("Failed to connect", "error", err, "user_id", req.UserID)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "failed to connect to centrifugo"}, http.StatusInternalServerError))
		return
	}

	sub, err := client.NewSubscription(req.Channel, centrifuge.SubscriptionConfig{
		GetToken: func(e centrifuge.SubscriptionTokenEvent) (string, error) {
			return newSubscriptionToken(e.Channel, user, m.subscriptionSecret, 0)
		},
	})
	if err != nil {
		client.Close()
		slog.Error("Failed to create subscription", "error", err, "user_id", req.UserID)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "failed to create subscription"}, http.StatusInternalServerError))
		return
	}

	instance := &connectionInstance{
		client:   client,
		sub:      sub,
		userID:   req.UserID,
		channel:  req.Channel,
		messages: make([]Message, 0, 100),
	}

	sub.OnPublication(func(e centrifuge.PublicationEvent) {
		msg := Message{
			Channel: req.Channel,
			// A JSON string holds UTF-8 only: binary bytes become U+FFFD.
			Data:      strings.ToValidUTF8(string(e.Data), "\uFFFD"),
			Timestamp: time.Now(),
		}

		instance.mu.Lock()
		instance.messages = append(instance.messages, msg)
		if len(instance.messages) > 1000 {
			instance.messages = instance.messages[1:]
		}
		instance.mu.Unlock()

		slog.Debug("Message received", "user_id", req.UserID, "channel", req.Channel)
	})

	if err := sub.Subscribe(); err != nil {
		client.Close()
		slog.Error("Failed to subscribe", "error", err, "user_id", req.UserID)
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "failed to subscribe"}, http.StatusInternalServerError))
		return
	}

	m.mu.Lock()
	m.connections[req.UserID] = instance
	m.mu.Unlock()

	slog.Info("WebSocket connection established", "user_id", req.UserID, "channel", req.Channel)

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":  "connected",
		"user_id": req.UserID,
		"channel": req.Channel,
	}))
}

func (m *Module) getMessagesHandler(w http.ResponseWriter, r *http.Request) {
	userIDStr := r.URL.Query().Get("user_id")
	if userIDStr == "" {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user_id is required"}, http.StatusBadRequest))
		return
	}

	var userID int
	if _, err := fmt.Sscanf(userIDStr, "%d", &userID); err != nil {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "invalid user_id"}, http.StatusBadRequest))
		return
	}

	m.mu.RLock()
	instance, ok := m.connections[userID]
	m.mu.RUnlock()

	if !ok {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user not connected"}, http.StatusNotFound))
		return
	}

	instance.mu.RLock()
	messages := make([]Message, len(instance.messages))
	copy(messages, instance.messages)
	instance.mu.RUnlock()

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"user_id":  userID,
		"channel":  instance.channel,
		"messages": messages,
		"count":    len(messages),
	}))
}

func (m *Module) disconnectHandler(w http.ResponseWriter, r *http.Request) {
	userIDStr := r.URL.Query().Get("user_id")
	if userIDStr == "" {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user_id is required"}, http.StatusBadRequest))
		return
	}

	var userID int
	if _, err := fmt.Sscanf(userIDStr, "%d", &userID); err != nil {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "invalid user_id"}, http.StatusBadRequest))
		return
	}

	m.mu.Lock()
	instance, ok := m.connections[userID]
	if ok {
		delete(m.connections, userID)
	}
	m.mu.Unlock()

	if !ok {
		_ = rest.Respond(r.Context(), w, rest.JSONStatus(map[string]string{"error": "user not connected"}, http.StatusNotFound))
		return
	}

	if instance.client != nil {
		instance.client.Close()
	}

	slog.Info("WebSocket connection disconnected", "user_id", userID)

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":  "disconnected",
		"user_id": userID,
	}))
}

func (m *Module) getStatusHandler(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	status := make([]map[string]any, 0, len(m.connections))
	for userID, instance := range m.connections {
		instance.mu.RLock()
		messageCount := len(instance.messages)
		instance.mu.RUnlock()

		status = append(status, map[string]any{
			"user_id":       userID,
			"channel":       instance.channel,
			"message_count": messageCount,
		})
	}

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"connections": status,
		"count":       len(status),
	}))
}

func newConnToken(user, secret string, ttl time.Duration) (string, error) {
	claims := jwt.MapClaims{"sub": user}
	if ttl > 0 {
		claims["exp"] = time.Now().Add(ttl).Unix()
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}

func newSubscriptionToken(channel, user, secret string, ttl time.Duration) (string, error) {
	claims := jwt.MapClaims{"channel": channel, "sub": user}
	if ttl > 0 {
		claims["exp"] = time.Now().Add(ttl).Unix()
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}
