package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

const (
	defaultPort                   = "8080"
	defaultPaymentDelaySeconds    = 3
	defaultSyncCapacity           = 1
	defaultWorkerGoroutines       = 1
	defaultQueueWaitSeconds       = 20
	defaultQueueMaxMessages       = 10
	defaultQueueVisibilitySeconds = 30
)

type Item struct {
	SKU      string `json:"sku"`
	Name     string `json:"name"`
	Quantity int    `json:"quantity"`
}

type Order struct {
	OrderID    string    `json:"order_id"`
	CustomerID int       `json:"customer_id"`
	Status     string    `json:"status"`
	Items      []Item    `json:"items"`
	CreatedAt  time.Time `json:"created_at"`
}

type OrderMessage struct {
	Order Order `json:"order"`
}

type OrderRequest struct {
	CustomerID int    `json:"customer_id"`
	Items      []Item `json:"items"`
}

type OrderResponse struct {
	OrderID    string    `json:"order_id"`
	CustomerID int       `json:"customer_id"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	Message    string    `json:"message,omitempty"`
}

type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

type MetricsResponse struct {
	SyncAccepted               uint64 `json:"sync_accepted"`
	SyncCompleted              uint64 `json:"sync_completed"`
	AsyncAccepted              uint64 `json:"async_accepted"`
	WorkerProcessed            uint64 `json:"worker_processed"`
	WorkerFailed               uint64 `json:"worker_failed"`
	InflightPayments           int64  `json:"inflight_payments"`
	LastKnownWorkerConcurrency int64  `json:"last_known_worker_concurrency"`
}

type QueueMessage struct {
	ID            string
	ReceiptHandle string
	Body          string
}

type MessagePublisher interface {
	PublishOrder(ctx context.Context, order Order) error
}

type QueueClient interface {
	ReceiveOrders(ctx context.Context, maxMessages int32, waitSeconds int32, visibilityTimeout int32) ([]QueueMessage, error)
	DeleteMessage(ctx context.Context, receiptHandle string) error
}

type PaymentProcessor interface {
	Process(ctx context.Context, order Order) error
}

type ServiceMetrics struct {
	syncAccepted               atomic.Uint64
	syncCompleted              atomic.Uint64
	asyncAccepted              atomic.Uint64
	workerProcessed            atomic.Uint64
	workerFailed               atomic.Uint64
	inflightPayments           atomic.Int64
	lastKnownWorkerConcurrency atomic.Int64
}

func (m *ServiceMetrics) Snapshot() MetricsResponse {
	return MetricsResponse{
		SyncAccepted:               m.syncAccepted.Load(),
		SyncCompleted:              m.syncCompleted.Load(),
		AsyncAccepted:              m.asyncAccepted.Load(),
		WorkerProcessed:            m.workerProcessed.Load(),
		WorkerFailed:               m.workerFailed.Load(),
		InflightPayments:           m.inflightPayments.Load(),
		LastKnownWorkerConcurrency: m.lastKnownWorkerConcurrency.Load(),
	}
}

type PaymentGateway struct {
	delay   time.Duration
	limiter chan struct{}
	metrics *ServiceMetrics
}

func NewPaymentGateway(delay time.Duration, capacity int, metrics *ServiceMetrics) *PaymentGateway {
	if capacity < 1 {
		capacity = 1
	}
	return &PaymentGateway{
		delay:   delay,
		limiter: make(chan struct{}, capacity),
		metrics: metrics,
	}
}

func (p *PaymentGateway) Process(ctx context.Context, _ Order) error {
	select {
	case p.limiter <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-p.limiter }()

	p.metrics.inflightPayments.Add(1)
	defer p.metrics.inflightPayments.Add(-1)

	timer := time.NewTimer(p.delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type SNSPublisher struct {
	client   *sns.Client
	topicARN string
}

func (p *SNSPublisher) PublishOrder(ctx context.Context, order Order) error {
	body, err := json.Marshal(OrderMessage{Order: order})
	if err != nil {
		return err
	}

	_, err = p.client.Publish(ctx, &sns.PublishInput{
		TopicArn:          &p.topicARN,
		Message:           stringPtr(string(body)),
		MessageAttributes: map[string]snstypes.MessageAttributeValue{"event_type": {DataType: stringPtr("String"), StringValue: stringPtr("order.created")}},
	})
	return err
}

type SQSQueueClient struct {
	client   *sqs.Client
	queueURL string
}

func (q *SQSQueueClient) ReceiveOrders(ctx context.Context, maxMessages int32, waitSeconds int32, visibilityTimeout int32) ([]QueueMessage, error) {
	resp, err := q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:              &q.queueURL,
		MaxNumberOfMessages:   maxMessages,
		WaitTimeSeconds:       waitSeconds,
		VisibilityTimeout:     visibilityTimeout,
		MessageAttributeNames: []string{"All"},
		MessageSystemAttributeNames: []types.MessageSystemAttributeName{
			types.MessageSystemAttributeNameApproximateReceiveCount,
		},
	})
	if err != nil {
		return nil, err
	}

	messages := make([]QueueMessage, 0, len(resp.Messages))
	for _, msg := range resp.Messages {
		messages = append(messages, QueueMessage{
			ID:            valueOf(msg.MessageId),
			ReceiptHandle: valueOf(msg.ReceiptHandle),
			Body:          valueOf(msg.Body),
		})
	}
	return messages, nil
}

func (q *SQSQueueClient) DeleteMessage(ctx context.Context, receiptHandle string) error {
	_, err := q.client.DeleteMessage(ctx, &sqs.DeleteMessageInput{
		QueueUrl:      &q.queueURL,
		ReceiptHandle: &receiptHandle,
	})
	return err
}

type Server struct {
	publisher MessagePublisher
	payment   PaymentProcessor
	metrics   *ServiceMetrics
}

func NewServer(publisher MessagePublisher, payment PaymentProcessor, metrics *ServiceMetrics) *Server {
	return &Server{publisher: publisher, payment: payment, metrics: metrics}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/orders/sync", s.handleSyncOrder)
	mux.HandleFunc("/orders/async", s.handleAsyncOrder)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, s.metrics.Snapshot())
}

func (s *Server) handleSyncOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}

	order, err := parseOrderRequest(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "INVALID_ORDER", Message: err.Error()})
		return
	}

	s.metrics.syncAccepted.Add(1)
	order.Status = "processing"
	if err := s.payment.Process(r.Context(), order); err != nil {
		writeJSON(w, http.StatusGatewayTimeout, ErrorResponse{Error: "PAYMENT_TIMEOUT", Message: err.Error()})
		return
	}

	order.Status = "completed"
	s.metrics.syncCompleted.Add(1)
	writeJSON(w, http.StatusOK, OrderResponse{
		OrderID:    order.OrderID,
		CustomerID: order.CustomerID,
		Status:     order.Status,
		CreatedAt:  order.CreatedAt,
		Message:    "order processed synchronously",
	})
}

func (s *Server) handleAsyncOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}

	order, err := parseOrderRequest(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "INVALID_ORDER", Message: err.Error()})
		return
	}

	if s.publisher == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "ASYNC_DISABLED", Message: "message publisher is not configured"})
		return
	}

	if err := s.publisher.PublishOrder(r.Context(), order); err != nil {
		writeJSON(w, http.StatusBadGateway, ErrorResponse{Error: "PUBLISH_FAILED", Message: err.Error()})
		return
	}

	s.metrics.asyncAccepted.Add(1)
	writeJSON(w, http.StatusAccepted, OrderResponse{
		OrderID:    order.OrderID,
		CustomerID: order.CustomerID,
		Status:     order.Status,
		CreatedAt:  order.CreatedAt,
		Message:    "order accepted for async processing",
	})
}

func parseOrderRequest(r *http.Request) (Order, error) {
	defer r.Body.Close()

	var req OrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return Order{}, errors.New("request body must be valid JSON")
	}
	if req.CustomerID <= 0 {
		return Order{}, errors.New("customer_id must be greater than zero")
	}
	if len(req.Items) == 0 {
		return Order{}, errors.New("items must contain at least one item")
	}
	for _, item := range req.Items {
		if strings.TrimSpace(item.SKU) == "" || item.Quantity <= 0 {
			return Order{}, errors.New("each item requires sku and quantity > 0")
		}
	}

	now := time.Now().UTC()
	return Order{
		OrderID:    fmt.Sprintf("ord-%d", now.UnixNano()),
		CustomerID: req.CustomerID,
		Status:     "pending",
		Items:      req.Items,
		CreatedAt:  now,
	}, nil
}

type Worker struct {
	queue              QueueClient
	payment            PaymentProcessor
	metrics            *ServiceMetrics
	workerGoroutines   int
	waitSeconds        int32
	maxMessages        int32
	visibilityTimeout  int32
}

func NewWorker(queue QueueClient, payment PaymentProcessor, metrics *ServiceMetrics, workerGoroutines int) *Worker {
	if workerGoroutines < 1 {
		workerGoroutines = defaultWorkerGoroutines
	}
	metrics.lastKnownWorkerConcurrency.Store(int64(workerGoroutines))
	return &Worker{
		queue:             queue,
		payment:           payment,
		metrics:           metrics,
		workerGoroutines:  workerGoroutines,
		waitSeconds:       defaultQueueWaitSeconds,
		maxMessages:       defaultQueueMaxMessages,
		visibilityTimeout: defaultQueueVisibilitySeconds,
	}
}

func (w *Worker) Run(ctx context.Context) error {
	sem := make(chan struct{}, w.workerGoroutines)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		messages, err := w.queue.ReceiveOrders(ctx, w.maxMessages, w.waitSeconds, w.visibilityTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Printf("receive error: %v", err)
			time.Sleep(1 * time.Second)
			continue
		}

		for _, msg := range messages {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}

			message := msg
			go func() {
				defer func() { <-sem }()
				if err := w.processMessage(ctx, message); err != nil {
					w.metrics.workerFailed.Add(1)
					log.Printf("worker failed for message %s: %v", message.ID, err)
					return
				}
				w.metrics.workerProcessed.Add(1)
			}()
		}
	}
}

func (w *Worker) processMessage(ctx context.Context, msg QueueMessage) error {
	decodedOrder, err := decodeQueueOrder(msg.Body)
	if err != nil {
		return err
	}
	if err := w.payment.Process(ctx, decodedOrder); err != nil {
		return err
	}
	return w.queue.DeleteMessage(ctx, msg.ReceiptHandle)
}

func decodeQueueOrder(body string) (Order, error) {
	var envelope struct {
		Message string `json:"Message"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err == nil && strings.TrimSpace(envelope.Message) != "" {
		body = envelope.Message
	}

	var msg OrderMessage
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		return Order{}, err
	}
	return msg.Order, nil
}

type LambdaHandler struct {
	payment PaymentProcessor
}

func (h *LambdaHandler) Handle(ctx context.Context, event events.SNSEvent) error {
	for _, record := range event.Records {
		order, err := decodeQueueOrder(record.SNS.Message)
		if err != nil {
			return err
		}
		log.Printf("lambda processing order_id=%s customer_id=%d", order.OrderID, order.CustomerID)
		start := time.Now()
		if err := h.payment.Process(ctx, order); err != nil {
			return err
		}
		log.Printf("lambda completed order_id=%s duration=%s", order.OrderID, time.Since(start))
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func loadRuntimeConfig() (string, int, int, string, string, string, time.Duration, error) {
	mode := getEnv("APP_MODE", "api")
	syncCapacity := getEnvInt("SYNC_PROCESSOR_CAPACITY", defaultSyncCapacity)
	workerGoroutines := getEnvInt("WORKER_GOROUTINES", defaultWorkerGoroutines)
	topicARN := strings.TrimSpace(os.Getenv("SNS_TOPIC_ARN"))
	queueURL := strings.TrimSpace(os.Getenv("SQS_QUEUE_URL"))
	region := getEnv("AWS_REGION", "us-east-1")
	delaySeconds := getEnvInt("PAYMENT_DELAY_SECONDS", defaultPaymentDelaySeconds)
	if delaySeconds < 1 {
		return "", 0, 0, "", "", "", 0, errors.New("PAYMENT_DELAY_SECONDS must be >= 1")
	}
	return mode, syncCapacity, workerGoroutines, topicARN, queueURL, region, time.Duration(delaySeconds) * time.Second, nil
}

func main() {
	mode, syncCapacity, workerGoroutines, topicARN, queueURL, region, paymentDelay, err := loadRuntimeConfig()
	if err != nil {
		log.Fatal(err)
	}

	metrics := &ServiceMetrics{}
	payment := NewPaymentGateway(paymentDelay, syncCapacity, metrics)

	switch mode {
	case "api":
		var publisher MessagePublisher
		if topicARN != "" {
			cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(region))
			if err != nil {
				log.Fatalf("aws config: %v", err)
			}
			publisher = &SNSPublisher{client: sns.NewFromConfig(cfg), topicARN: topicARN}
		}
		runAPIServer(NewServer(publisher, payment, metrics))
	case "worker":
		if queueURL == "" {
			log.Fatal("SQS_QUEUE_URL is required in worker mode")
		}
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(region))
		if err != nil {
			log.Fatalf("aws config: %v", err)
		}
		worker := NewWorker(&SQSQueueClient{client: sqs.NewFromConfig(cfg), queueURL: queueURL}, payment, metrics, workerGoroutines)
		runWorker(worker)
	case "lambda":
		handler := &LambdaHandler{payment: payment}
		lambda.Start(handler.Handle)
	default:
		log.Fatalf("unsupported APP_MODE %q", mode)
	}
}

func runAPIServer(server *Server) {
	port := getEnv("PORT", defaultPort)
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           server.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("api listening on :%s", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func runWorker(worker *Worker) {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	log.Printf("worker starting with concurrency=%d", worker.workerGoroutines)
	err := worker.Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("worker stopped with error: %v", err)
	}
}

func getEnv(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func getEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return parsed
}

func stringPtr(v string) *string {
	return &v
}

func valueOf(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
