# Order Processing Service

This service runs in three modes from the same Go binary:

- `APP_MODE=api` serves synchronous and asynchronous order submission endpoints
- `APP_MODE=worker` polls SQS and processes queued orders concurrently
- `APP_MODE=lambda` executes the same payment-processing flow inside AWS Lambda

## Endpoints

- `POST /orders/sync`
- `POST /orders/async`
- `GET /health`
- `GET /metrics`

## Key Environment Variables

- `PAYMENT_DELAY_SECONDS` default `3`
- `SYNC_PROCESSOR_CAPACITY` default `1`
- `WORKER_GOROUTINES` default `1`
- `SNS_TOPIC_ARN` required for async publishing from API mode
- `SQS_QUEUE_URL` required for worker mode

## Local Commands

```powershell
go test ./...
go run .
```
