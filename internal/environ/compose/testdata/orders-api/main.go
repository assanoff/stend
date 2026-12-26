// Command orders-api is the service of stend's integration test: it keeps
// orders in PostgreSQL and charges each new one at payments, a service its
// stand stubs with the mock engine of stend.
//
//	orders-api           serve the API on :8080, gRPC health on :9090
//	orders-api migrate   drop the orders and create the table again
//
// DATABASE_URL names the database, PAYMENTS_URL the payments service and
// PAYMENTS_ADDR its gRPC API; GET /feature answers FEATURE.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const schema = `CREATE TABLE IF NOT EXISTS orders (
	id         bigserial PRIMARY KEY,
	customer   text   NOT NULL,
	amount     bigint NOT NULL,
	status     text   NOT NULL,
	payment_id text   NOT NULL DEFAULT ''
)`

// order is an order as the API shows it.
type order struct {
	ID        int64  `json:"id"`
	Customer  string `json:"customer"`
	Amount    int64  `json:"amount"`
	Status    string `json:"status"`
	PaymentID string `json:"payment_id,omitempty"`
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	db, err := sql.Open("pgx", os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if _, err := db.Exec("DROP TABLE IF EXISTS orders"); err != nil {
			return err
		}
		_, err = db.Exec(schema)
		return err
	}
	if _, err := db.Exec(schema); err != nil {
		return err
	}

	conn, err := grpc.NewClient(os.Getenv("PAYMENTS_ADDR"),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	a := &api{db: db, payments: os.Getenv("PAYMENTS_URL"), conn: conn,
		client: &http.Client{Timeout: 5 * time.Second}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("POST /orders", a.create)
	mux.HandleFunc("GET /orders", a.list)
	mux.HandleFunc("GET /orders/{id}", a.get)
	mux.HandleFunc("GET /payments/{id}", a.payment)
	mux.HandleFunc("GET /feature", feature)
	srv := &http.Server{Addr: ":8080", Handler: mux,
		ReadHeaderTimeout: 5 * time.Second}

	// SIGTERM ends the process by a return from main: a binary built with
	// -cover writes its coverage counters then.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt,
		syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(),
			5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	// The gRPC API: the health service of grpc-go, described by reflection.
	l, err := net.Listen("tcp", ":9090")
	if err != nil {
		return err
	}
	rpc := grpc.NewServer()
	healthpb.RegisterHealthServer(rpc, health.NewServer())
	reflection.Register(rpc)
	go func() { _ = rpc.Serve(l) }()
	defer rpc.Stop()

	log.Print("orders-api listens on :8080")
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// api serves the orders.
type api struct {
	db       *sql.DB
	payments string
	client   *http.Client
	conn     *grpc.ClientConn // to payments
}

// feature answers FEATURE of the environment: a suite with a matrix of it
// starts the application again with each value.
func feature(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK,
		map[string]string{"feature": os.Getenv("FEATURE")})
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	if err := a.db.PingContext(r.Context()); err != nil {
		reply(w, http.StatusServiceUnavailable, map[string]string{
			"status": "down", "error": err.Error()})
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "ok"})
}

// create stores a new order and charges it at payments: 201 with the paid
// order, 502 with the failed one when payments does not take it.
func (a *api) create(w http.ResponseWriter, r *http.Request) {
	var o order
	if err := json.NewDecoder(r.Body).Decode(&o); err != nil ||
		o.Customer == "" || o.Amount <= 0 {
		reply(w, http.StatusBadRequest, map[string]string{
			"error": "want a customer and a positive amount"})
		return
	}
	o.Status = "new"
	err := a.db.QueryRowContext(r.Context(), `INSERT INTO orders
		(customer, amount, status) VALUES ($1, $2, $3) RETURNING id`,
		o.Customer, o.Amount, o.Status).Scan(&o.ID)
	if err != nil {
		reply(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error()})
		return
	}
	status := http.StatusCreated
	o.Status = "paid"
	if o.PaymentID, err = a.charge(r.Context(), o); err != nil {
		log.Printf("order %d: %v", o.ID, err)
		status, o.Status = http.StatusBadGateway, "failed"
	}
	_, err = a.db.ExecContext(r.Context(), `UPDATE orders
		SET status = $2, payment_id = $3 WHERE id = $1`,
		o.ID, o.Status, o.PaymentID)
	if err != nil {
		reply(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error()})
		return
	}
	reply(w, status, o)
}

// charge asks payments to charge the order and returns the payment's id.
func (a *api) charge(ctx context.Context, o order) (string, error) {
	body, err := json.Marshal(map[string]any{"order_id": o.ID,
		"customer": o.Customer, "amount": o.Amount})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.payments+"/v1/payments", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("payments: %s", resp.Status)
	}
	var p struct {
		PaymentID string `json:"payment_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", fmt.Errorf("payments: %w", err)
	}
	return p.PaymentID, nil
}

// payment answers what the gRPC API of payments tells about a payment, 502 with
// the code when it refuses. The messages are well-known types, so the call needs
// no generated code. It is compressed, as the calls of some services are.
func (a *api) payment(w http.ResponseWriter, r *http.Request) {
	p := &structpb.Struct{}
	err := a.conn.Invoke(r.Context(), "/payments.v1.Payments/Status",
		wrapperspb.String(r.PathValue("id")), p,
		grpc.UseCompressor(gzip.Name))
	if err != nil {
		st := status.Convert(err)
		reply(w, http.StatusBadGateway, map[string]string{
			"code": st.Code().String(), "error": st.Message()})
		return
	}
	reply(w, http.StatusOK, p.AsMap())
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		reply(w, http.StatusNotFound, map[string]string{"error": "no order"})
		return
	}
	o := order{ID: id}
	err = a.db.QueryRowContext(r.Context(), `SELECT customer, amount, status,
		payment_id FROM orders WHERE id = $1`, id).Scan(&o.Customer,
		&o.Amount, &o.Status, &o.PaymentID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		reply(w, http.StatusNotFound, map[string]string{"error": "no order"})
	case err != nil:
		reply(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error()})
	default:
		reply(w, http.StatusOK, o)
	}
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, customer, amount,
		status, payment_id FROM orders ORDER BY id`)
	if err != nil {
		reply(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error()})
		return
	}
	defer rows.Close()
	orders := []order{}
	for rows.Next() {
		var o order
		err := rows.Scan(&o.ID, &o.Customer, &o.Amount, &o.Status,
			&o.PaymentID)
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]string{
				"error": err.Error()})
			return
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		reply(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error()})
		return
	}
	reply(w, http.StatusOK, orders)
}

// reply writes v as JSON with status.
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
