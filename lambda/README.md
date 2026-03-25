# Lambda Packaging

This project uses the same Go codebase for ECS and Lambda. Lambda runs with:

- `APP_MODE=lambda`
- runtime `provided.al2`
- memory `512`
- reserved concurrency `2` by default

Build the Lambda package before `terraform apply`:

```powershell
powershell -ExecutionPolicy Bypass -File lambda/build_lambda.ps1
```

Safety notes:

- Never run Locust while Lambda is subscribed to the SNS topic.
- Use only 5-10 manual async orders for observation.
- Remove or disable the Lambda subscription when evidence collection is complete.
