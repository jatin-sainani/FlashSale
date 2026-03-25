import random

from locust import FastHttpUser, between, task


ITEM_CATALOG = [
    {"sku": "sku-keyboard", "name": "Mechanical Keyboard"},
    {"sku": "sku-mouse", "name": "Wireless Mouse"},
    {"sku": "sku-headset", "name": "Gaming Headset"},
    {"sku": "sku-webcam", "name": "HD Webcam"},
]


def build_order():
    item_count = random.randint(1, 3)
    items = []
    for _ in range(item_count):
        template = random.choice(ITEM_CATALOG)
        items.append(
            {
                "sku": template["sku"],
                "name": template["name"],
                "quantity": random.randint(1, 2),
            }
        )
    return {"customer_id": random.randint(1000, 9999), "items": items}


class SyncOrderUser(FastHttpUser):
    wait_time = between(0, 0.05)

    @task
    def create_sync_order(self):
        payload = build_order()
        with self.client.post("/orders/sync", json=payload, name="POST /orders/sync", catch_response=True) as response:
            if response.status_code != 200:
                response.failure(f"unexpected status: {response.status_code}")
                return

            try:
                body = response.json()
            except ValueError:
                response.failure("invalid JSON response")
                return

            if body.get("status") != "completed":
                response.failure("sync order did not complete")
                return

            response.success()


class AsyncOrderUser(FastHttpUser):
    wait_time = between(0.1, 0.5)

    @task
    def create_async_order(self):
        payload = build_order()
        with self.client.post("/orders/async", json=payload, name="POST /orders/async", catch_response=True) as response:
            if response.status_code != 202:
                response.failure(f"unexpected status: {response.status_code}")
                return

            try:
                body = response.json()
            except ValueError:
                response.failure("invalid JSON response")
                return

            if body.get("status") != "pending":
                response.failure("async order did not remain pending")
                return

            response.success()
