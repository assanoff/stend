package websocket

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/skit/rest"
	"github.com/centrifugal/centrifuge-go"
	"github.com/golang-jwt/jwt/v5"

	"github.com/assanoff/stend/internal/core"
)

// maxMessages bounds the messages kept of a connection.
const maxMessages = 1000

// subscribeTimeout bounds the wait for Centrifugo to take a connection and its
// subscription.
const subscribeTimeout = 5 * time.Second

var errSubscribeTimeout = fmt.Errorf("no answer in %s", subscribeTimeout)

// connectionInstance is a user's connection with the messages it got.
type connectionInstance struct {
	client  *centrifuge.Client
	channel string

	mu       sync.RWMutex
	messages []message
}

// message is a recorded message, as the API answers it.
type message struct {
	Channel   string    `json:"channel"`
	Data      string    `json:"data"`
	Timestamp time.Time `json:"timestamp"`
}

type connectRequest struct {
	UserID  int    `json:"user_id"`
	Channel string `json:"channel"`
}

// record keeps a publication; the oldest one is dropped when there are
// maxMessages.
func (c *connectionInstance) record(e centrifuge.PublicationEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, message{
		Channel: c.channel,
		// A JSON string holds UTF-8 only: binary bytes become U+FFFD.
		Data:      strings.ToValidUTF8(string(e.Data), "\uFFFD"),
		Timestamp: time.Now(),
	})
	if len(c.messages) > maxMessages {
		c.messages = c.messages[1:]
	}
	slog.Debug("Message received", "channel", c.channel)
}

// close closes the connection to Centrifugo.
func (c *connectionInstance) close() {
	if c.client != nil {
		c.client.Close()
	}
}

// connectHandler connects a user to Centrifugo and subscribes to the channel,
// the user's own one by default.
func (p *Plugin) connectHandler(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		core.RespondError(w, r, http.StatusBadRequest, "invalid request")
		return
	}

	if req.UserID <= 0 {
		core.RespondError(w, r, http.StatusBadRequest, "user_id must be positive")
		return
	}

	req.Channel = cmp.Or(req.Channel, userName(req.UserID))

	p.mu.RLock()
	_, exists := p.connections[req.UserID]
	p.mu.RUnlock()
	if exists {
		core.RespondError(w, r, http.StatusConflict, "user already connected")
		return
	}

	instance, err := p.connect(r.Context(), req.UserID, req.Channel)
	if err != nil {
		core.RespondError(w, r, http.StatusInternalServerError, err.Error())
		return
	}

	p.mu.Lock()
	_, exists = p.connections[req.UserID] // by a request at the same time
	if !exists {
		p.connections[req.UserID] = instance
	}
	p.mu.Unlock()
	if exists {
		instance.close()
		core.RespondError(w, r, http.StatusConflict, "user already connected")
		return
	}

	slog.Info("WebSocket connection established", "user_id", req.UserID, "channel", req.Channel)

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":  "connected",
		"user_id": req.UserID,
		"channel": req.Channel,
	}))
}

// connect connects a user to Centrifugo and returns when the subscription to the
// channel is on: a message sent from then on is recorded. The error is the text
// of the answer.
func (p *Plugin) connect(ctx context.Context, userID int, channel string) (
	_ *connectionInstance, err error,
) {
	user := userName(userID)
	token, err := sign(jwt.MapClaims{"sub": user}, p.tokenSecret)
	if err != nil {
		return nil, fmt.Errorf("failed to create token: %w", err)
	}

	client := centrifuge.NewJsonClient(p.wsURL, centrifuge.Config{Token: token})
	defer func() {
		if err != nil {
			client.Close() // it would go on dialing
		}
	}()
	// The client tells the outcome by events, and goes on telling: the first
	// one counts.
	outcome := make(chan error, 1)
	settle := func(err error) {
		select {
		case outcome <- err:
		default:
		}
	}
	client.OnError(func(e centrifuge.ErrorEvent) { settle(e.Error) })
	client.OnDisconnected(func(e centrifuge.DisconnectedEvent) {
		settle(fmt.Errorf("disconnected: %s (%d)", e.Reason, e.Code))
	})
	if err := client.Connect(); err != nil {
		slog.Error("Failed to connect", "error", err, "user_id", userID)
		return nil, errors.New("failed to connect to centrifugo")
	}

	sub, err := client.NewSubscription(channel, centrifuge.SubscriptionConfig{
		GetToken: func(e centrifuge.SubscriptionTokenEvent) (string, error) {
			return sign(jwt.MapClaims{"channel": e.Channel, "sub": user}, p.subscriptionSecret)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create subscription: %w", err)
	}
	instance := &connectionInstance{client: client, channel: channel}
	sub.OnPublication(instance.record)
	sub.OnSubscribed(func(centrifuge.SubscribedEvent) { settle(nil) })
	sub.OnError(func(e centrifuge.SubscriptionErrorEvent) { settle(e.Error) })
	sub.OnUnsubscribed(func(e centrifuge.UnsubscribedEvent) {
		settle(fmt.Errorf("unsubscribed: %s (%d)", e.Reason, e.Code))
	})
	if err := sub.Subscribe(); err != nil {
		return nil, fmt.Errorf("failed to subscribe: %w", err)
	}

	ctx, cancel := context.WithTimeoutCause(ctx, subscribeTimeout, errSubscribeTimeout)
	defer cancel()
	select {
	case err = <-outcome:
	case <-ctx.Done():
		err = context.Cause(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to subscribe to %s: %w", channel, err)
	}
	return instance, nil
}

// userName returns the name of a user in Centrifugo, which is the user's own
// channel too.
func userName(userID int) string {
	return "user#" + strconv.Itoa(userID)
}

// messagesHandler answers with the messages of ?user_id=.
func (p *Plugin) messagesHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDParam(w, r)
	if !ok {
		return
	}

	p.mu.RLock()
	instance, ok := p.connections[userID]
	p.mu.RUnlock()
	if !ok {
		core.RespondError(w, r, http.StatusNotFound, "user not connected")
		return
	}

	instance.mu.RLock()
	messages := append([]message{}, instance.messages...) // an empty list is []
	instance.mu.RUnlock()

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"user_id":  userID,
		"channel":  instance.channel,
		"messages": messages,
		"count":    len(messages),
	}))
}

// disconnectHandler closes the connection of ?user_id= and drops its messages.
func (p *Plugin) disconnectHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDParam(w, r)
	if !ok {
		return
	}

	p.mu.Lock()
	instance, ok := p.connections[userID]
	delete(p.connections, userID)
	p.mu.Unlock()
	if !ok {
		core.RespondError(w, r, http.StatusNotFound, "user not connected")
		return
	}

	instance.close()
	slog.Info("WebSocket connection disconnected", "user_id", userID)

	_ = rest.Respond(r.Context(), w, rest.JSON(map[string]any{
		"status":  "disconnected",
		"user_id": userID,
	}))
}

// statusHandler answers with the connections.
func (p *Plugin) statusHandler(w http.ResponseWriter, r *http.Request) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	status := make([]map[string]any, 0, len(p.connections))
	for userID, instance := range p.connections {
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

// userIDParam returns ?user_id=; ok is false when it answered with an error.
func userIDParam(w http.ResponseWriter, r *http.Request) (userID int, ok bool) {
	text := r.URL.Query().Get("user_id")
	if text == "" {
		core.RespondError(w, r, http.StatusBadRequest, "user_id is required")
		return 0, false
	}
	userID, err := strconv.Atoi(text)
	if err != nil {
		core.RespondError(w, r, http.StatusBadRequest, "invalid user_id")
		return 0, false
	}
	return userID, true
}

// sign returns a token of Centrifugo with claims. It does not expire: it is for
// a stand.
func sign(claims jwt.MapClaims, secret string) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
}
