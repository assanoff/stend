package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
)

const (
	maxBody     = 1 << 16
	maxQuantity = 1000
)

// api answers the HTTP requests.
type api struct {
	log    *slog.Logger
	db     *store
	prices *prices
}

func (a *api) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("POST /orders", a.create)
	mux.HandleFunc("GET /orders", a.list)
	mux.HandleFunc("GET /orders/{id}", a.get)
	return limit(mux)
}

// limit bounds the time a request may spend, the calls it makes included.
func limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	if err := a.db.ping(r.Context()); err != nil {
		a.fail(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *api) create(w http.ResponseWriter, r *http.Request) {
	var o order
	body := http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(body).Decode(&o); err != nil {
		refuse(w, http.StatusBadRequest, "the body is not a JSON order")
		return
	}
	switch {
	case o.SKU == "":
		refuse(w, http.StatusBadRequest, "sku is required")
		return
	case o.Quantity < 1 || o.Quantity > maxQuantity:
		refuse(w, http.StatusBadRequest, "quantity must be 1 to 1000")
		return
	}
	price, err := a.prices.lookup(r.Context(), o.SKU)
	if err != nil {
		a.fail(w, err)
		return
	}
	o.Total = price * int64(o.Quantity)

	o, err = a.db.insert(r.Context(), o)
	if err != nil {
		a.fail(w, err)
		return
	}
	reply(w, http.StatusCreated, o)
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	orders, err := a.db.latest(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	reply(w, http.StatusOK, orders)
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		refuse(w, http.StatusBadRequest, "the id is not a number")
		return
	}
	o, err := a.db.find(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	reply(w, http.StatusOK, o)
}

// fail answers with the status of err. An error of a dependency is logged, and
// the client learns only which dependency it was.
func (a *api) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		refuse(w, http.StatusNotFound, "no such order")
	case errors.Is(err, errUnknownSKU):
		refuse(w, http.StatusUnprocessableEntity, "unknown sku")
	case errors.Is(err, errPricesTimeout):
		a.log.Error("request failed", "err", err)
		refuse(w, http.StatusGatewayTimeout, "the prices API is too slow")
	case errors.Is(err, errPrices):
		a.log.Error("request failed", "err", err)
		refuse(w, http.StatusBadGateway, "the prices API is unavailable")
	default:
		a.log.Error("request failed", "err", err)
		refuse(w, http.StatusServiceUnavailable, "the database is unavailable")
	}
}

func refuse(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The status is sent: a client that went away is all that can fail here.
	_ = json.NewEncoder(w).Encode(body)
}
