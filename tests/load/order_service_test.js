import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Rate, Trend } from 'k6/metrics';

// Custom Metrics
const ordersCreatedCounter = new Counter('orders_created_total');
const replaysCounter = new Counter('idempotent_replays_total');
const errorRate = new Rate('errors');
const orderCreationTrend = new Trend('order_creation_duration');

export const options = {
  stages: [
    { duration: '30s', target: 20 },  // Ramp up to 20 VUs
    { duration: '1m', target: 50 },   // Sustained load at 50 VUs
    { duration: '30s', target: 100 }, // Peak load at 100 VUs
    { duration: '30s', target: 0 },   // Ramp down to 0 VUs
  ],
  thresholds: {
    http_req_duration: ['p(95)<200', 'p(99)<500'], // SLA: 95% < 200ms, 99% < 500ms
    http_req_failed: ['rate<0.01'],                 // Error rate < 1%
    errors: ['rate<0.01'],
  },
};

const BASE_URL = __ENV.ORDER_SERVICE_URL || 'http://localhost:8000';

// Matches seed data: items 1-2 belong to restaurant 1, item 3 to restaurant 2.
// The server prices each item itself, so the client sends no price.
const MENU = [
  { restaurant_id: 1, item_id: 1 },
  { restaurant_id: 1, item_id: 2 },
  { restaurant_id: 2, item_id: 3 },
];

// Share of requests that simulate a client retry with the same Idempotency-Key.
const RETRY_RATE = 0.1;

export default function () {
  const menuItem = MENU[Math.floor(Math.random() * MENU.length)];
  const payload = JSON.stringify({
    customer_id: Math.floor(Math.random() * 2) + 1, // IDs 1 or 2
    restaurant_id: menuItem.restaurant_id,
    item_id: menuItem.item_id,
    quantity: Math.floor(Math.random() * 5) + 1,
  });

  const params = {
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': `k6-${__VU}-${__ITER}-${Date.now()}`,
    },
  };

  const res = http.post(`${BASE_URL}/orders`, payload, params);

  const success = check(res, {
    'status is 201': (r) => r.status === 201,
    'has order_id and total': (r) => r.json('order_id') > 0 && r.json('total_amount_paise') > 0,
  });

  errorRate.add(!success);
  orderCreationTrend.add(res.timings.duration);

  if (success) {
    ordersCreatedCounter.add(1);

    // A retry with the same key must return the original order, never create a second one.
    if (Math.random() < RETRY_RATE) {
      const retry = http.post(`${BASE_URL}/orders`, payload, params);
      const replayOk = check(retry, {
        'retry is 200 replay': (r) => r.status === 200 && r.headers['Idempotent-Replayed'] === 'true',
        'retry returns same order': (r) => r.json('order_id') === res.json('order_id'),
      });
      errorRate.add(!replayOk);
      if (replayOk) {
        replaysCounter.add(1);
      }
    }
  }

  sleep(0.1 + Math.random() * 0.4);
}
