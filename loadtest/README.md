# Load Testing

Set the target host:

```powershell
$env:TARGET_HOST = "http://localhost:8080"
```

Sync normal run:

```powershell
locust -f loadtest/locustfile.py SyncOrderUser --headless --host $env:TARGET_HOST -u 5 -r 1 -t 30s --csv loadtest/results_sync_normal
```

Sync flash run:

```powershell
locust -f loadtest/locustfile.py SyncOrderUser --headless --host $env:TARGET_HOST -u 20 -r 10 -t 60s --csv loadtest/results_sync_flash
```

Async flash run:

```powershell
locust -f loadtest/locustfile.py AsyncOrderUser --headless --host $env:TARGET_HOST -u 20 -r 10 -t 60s --csv loadtest/results_async_flash
```

Worker scaling runs:

```powershell
locust -f loadtest/locustfile.py AsyncOrderUser --headless --host $env:TARGET_HOST -u 20 -r 10 -t 60s --csv loadtest/results_worker_scale_5
locust -f loadtest/locustfile.py AsyncOrderUser --headless --host $env:TARGET_HOST -u 20 -r 10 -t 60s --csv loadtest/results_worker_scale_20
locust -f loadtest/locustfile.py AsyncOrderUser --headless --host $env:TARGET_HOST -u 20 -r 10 -t 60s --csv loadtest/results_worker_scale_100
```

Lambda safety rules:

- Do not run Locust after Lambda is subscribed to SNS.
- Keep Lambda reserved concurrency low.
- Send only 5-10 manual `curl` requests for cold-start observation.
