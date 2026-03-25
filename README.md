# Flash Sale

Flash Sale is an event-driven order processing service written in Go. It supports synchronous checkout, asynchronous queue-backed ingestion, and an optional Lambda subscriber for burst handling, all from the same application codebase.

## Highlights

- Synchronous and asynchronous order submission endpoints
- Shared processing logic across API, ECS worker, and Lambda
- Terraform provisioning for VPC, ALB, ECS, ECR, SNS, SQS, and logging
- Locust scenarios for comparing normal traffic, flash traffic, and worker scaling

## Repository Layout

- `src/` Go application, tests, and container build
- `terraform/` infrastructure for AWS deployment
- `loadtest/` Locust workloads for sync and async order flows
- `lambda/` Lambda packaging helper for the shared Go binary

## Local Development

```powershell
cd src
go test ./...
go run .
```

The default runtime mode is `api`, which exposes:

- `POST /orders/sync`
- `POST /orders/async`
- `GET /health`
- `GET /metrics`

## Deployment

If Lambda support is enabled, build the Lambda bundle before applying Terraform:

```powershell
powershell -ExecutionPolicy Bypass -File lambda/build_lambda.ps1
cd terraform
terraform init
terraform apply
```

The Terraform stack builds and pushes container images, provisions the network and ECS services, and wires SNS, SQS, and Lambda for asynchronous order processing.

## Load Testing

`loadtest/README.md` contains example Locust commands for:

- synchronous baseline traffic
- synchronous flash-sale traffic
- asynchronous queue-backed traffic
- worker-scaling runs

When Lambda is subscribed to the SNS topic, avoid high-volume Locust runs against `POST /orders/async`. The repository intentionally excludes generated CSV outputs, Terraform state, and packaging artifacts.
