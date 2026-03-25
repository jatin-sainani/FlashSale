package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type publisherStub struct {
	orders []Order
	err    error
}

func (p *publisherStub) PublishOrder(_ context.Context, order Order) error {
	if p.err != nil {
		return p.err
	}
	p.orders = append(p.orders, order)
	return nil
}

type paymentStub struct {
	delay time.Duration
	err   error
	calls int
}

func (p *paymentStub) Process(ctx context.Context, _ Order) error {
	p.calls++
	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return p.err
}

type queueStub struct {
	messages []QueueMessage
	deleted  []string
	err      error
}

func (q *queueStub) ReceiveOrders(ctx context.Context, _, _, _ int32) ([]QueueMessage, error) {
	if q.err != nil {
		return nil, q.err
	}
	if len(q.messages) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	msgs := q.messages
	q.messages = nil
	return msgs, nil
}

func (q *queueStub) DeleteMessage(_ context.Context, receiptHandle string) error {
	q.deleted = append(q.deleted, receiptHandle)
	return nil
}

func makeTestServer(publisher MessagePublisher, payment PaymentProcessor) *Server {
	return NewServer(publisher, payment, &ServiceMetrics{})
}

func TestSyncOrderSuccess(t *testing.T) {
	server := makeTestServer(nil, &paymentStub{})
	req := httptest.NewRequest(http.MethodPost, "/orders/sync", strings.NewReader(`{"customer_id":123,"items":[{"sku":"sku-1","name":"Keyboard","quantity":1}]}`))
	rec := httptest.NewRecorder()

	server.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var got OrderResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != "completed" {
		t.Fatalf("expected completed, got %q", got.Status)
	}
}

func TestSyncOrderBlocksForPaymentDelay(t *testing.T) {
	server := makeTestServer(nil, &paymentStub{delay: 80 * time.Millisecond})
	req := httptest.NewRequest(http.MethodPost, "/orders/sync", strings.NewReader(`{"customer_id":123,"items":[{"sku":"sku-1","name":"Keyboard","quantity":1}]}`))
	rec := httptest.NewRecorder()

	start := time.Now()
	server.routes().ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if elapsed < 70*time.Millisecond {
		t.Fatalf("expected sync endpoint to wait, took %s", elapsed)
	}
}

func TestAsyncOrderReturnsImmediately(t *testing.T) {
	pub := &publisherStub{}
	server := makeTestServer(pub, &paymentStub{delay: 200 * time.Millisecond})

	start := time.Now()
	req := httptest.NewRequest(http.MethodPost, "/orders/async", strings.NewReader(`{"customer_id":123,"items":[{"sku":"sku-1","name":"Keyboard","quantity":1}]}`))
	rec := httptest.NewRecorder()
	server.routes().ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("expected async endpoint to return quickly, took %s", elapsed)
	}
	if len(pub.orders) != 1 {
		t.Fatalf("expected one published order, got %d", len(pub.orders))
	}
}

func TestInvalidOrderReturns400(t *testing.T) {
	server := makeTestServer(nil, &paymentStub{})
	req := httptest.NewRequest(http.MethodPost, "/orders/sync", strings.NewReader(`{"customer_id":0,"items":[]}`))
	rec := httptest.NewRecorder()

	server.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

func TestHealthEndpointReturns200(t *testing.T) {
	server := makeTestServer(nil, &paymentStub{})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	server.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestWorkerDeletesOnlyAfterSuccess(t *testing.T) {
	queue := &queueStub{
		messages: []QueueMessage{{ID: "1", ReceiptHandle: "rh-1", Body: `{"Message":"{\"order\":{\"order_id\":\"ord-1\",\"customer_id\":123,\"status\":\"pending\",\"items\":[{\"sku\":\"sku-1\",\"name\":\"Keyboard\",\"quantity\":1}],\"created_at\":\"2026-03-15T00:00:00Z\"}}"}`}},
	}
	metrics := &ServiceMetrics{}
	worker := NewWorker(queue, &paymentStub{}, metrics, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_ = worker.Run(ctx)

	if len(queue.deleted) != 1 {
		t.Fatalf("expected delete after success, got %d deletes", len(queue.deleted))
	}
}

func TestWorkerDoesNotDeleteAfterFailure(t *testing.T) {
	queue := &queueStub{
		messages: []QueueMessage{{ID: "1", ReceiptHandle: "rh-1", Body: `{"Message":"{\"order\":{\"order_id\":\"ord-1\",\"customer_id\":123,\"status\":\"pending\",\"items\":[{\"sku\":\"sku-1\",\"name\":\"Keyboard\",\"quantity\":1}],\"created_at\":\"2026-03-15T00:00:00Z\"}}"}`}},
	}
	metrics := &ServiceMetrics{}
	worker := NewWorker(queue, &paymentStub{err: errors.New("boom")}, metrics, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_ = worker.Run(ctx)

	if len(queue.deleted) != 0 {
		t.Fatalf("expected no delete on failure, got %d deletes", len(queue.deleted))
	}
}

func TestPaymentLimiterBoundsConcurrency(t *testing.T) {
	metrics := &ServiceMetrics{}
	payment := NewPaymentGateway(60*time.Millisecond, 1, metrics)

	order := Order{OrderID: "ord-1"}
	start := time.Now()

	done1 := make(chan error, 1)
	done2 := make(chan error, 1)
	go func() { done1 <- payment.Process(context.Background(), order) }()
	time.Sleep(5 * time.Millisecond)
	go func() { done2 <- payment.Process(context.Background(), order) }()

	if err := <-done1; err != nil {
		t.Fatalf("first process err: %v", err)
	}
	if err := <-done2; err != nil {
		t.Fatalf("second process err: %v", err)
	}

	elapsed := time.Since(start)
	if elapsed < 110*time.Millisecond {
		t.Fatalf("expected serialized processing, took %s", elapsed)
	}
}

func TestSNSPublishWrapperBuildsPayload(t *testing.T) {
	order := Order{
		OrderID:    "ord-1",
		CustomerID: 123,
		Status:     "pending",
		Items:      []Item{{SKU: "sku-1", Quantity: 1}},
		CreatedAt:  time.Now().UTC(),
	}
	body, err := json.Marshal(OrderMessage{Order: order})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded OrderMessage
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Order.OrderID != order.OrderID {
		t.Fatalf("expected %q, got %q", order.OrderID, decoded.Order.OrderID)
	}
}
