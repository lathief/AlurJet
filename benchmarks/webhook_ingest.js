import http from 'k6/http';
import { check } from 'k6';
import { Counter, Rate } from 'k6/metrics';

const acceptedCount = new Counter('alurjet_bench_accepted');
const capacity429Count = new Counter('alurjet_bench_capacity_429');
const unexpectedErrorRate = new Rate('alurjet_bench_unexpected_error');

const baseURL = __ENV.ALURJET_BASE_URL || 'http://api:8080';
const flowSlug = __ENV.ALURJET_FLOW_SLUG || 'order-to-api';
const webhookToken = __ENV.ALURJET_WEBHOOK_TOKEN || '';
const runID = __ENV.ALURJET_BENCH_RUN_ID || String(Date.now());

export const options = {
  scenarios: {
    ingest_load: {
      executor: 'constant-arrival-rate',
      rate: Number(__ENV.ALURJET_BENCH_RPS || 25),
      timeUnit: '1s',
      duration: __ENV.ALURJET_BENCH_DURATION || '30s',
      preAllocatedVUs: Number(__ENV.ALURJET_BENCH_VUS || 10),
      maxVUs: Number(__ENV.ALURJET_BENCH_MAX_VUS || 30),
    },
  },
  thresholds: {
    alurjet_bench_unexpected_error: ['rate==0'],
    http_req_duration: ['p(95)<500'],
  },
};

export default function () {
  if (!webhookToken) {
    throw new Error('ALURJET_WEBHOOK_TOKEN environment variable is required');
  }

  const eventID = `bench-${runID}-${__VU}-${__ITER}`;
  const payload = JSON.stringify({
    order_id: `ORD-${__VU}-${__ITER}`,
    total: 150000 + __ITER,
  });

  const res = http.post(`${baseURL}/api/v1/webhooks/${flowSlug}`, payload, {
    headers: {
      'Content-Type': 'application/json',
      'X-Webhook-Token': webhookToken,
      'X-Event-ID': eventID,
    },
    tags: { name: 'webhook_ingest' },
  });

  const ok = check(res, {
    'status is 202 or 429': (r) => r.status === 202 || r.status === 429,
    'has X-Request-ID header': (r) => Boolean(r.headers['X-Request-Id'] || r.headers['X-Request-ID']),
  });

  if (res.status === 202) {
    acceptedCount.add(1);
    unexpectedErrorRate.add(0);
  } else if (res.status === 429) {
    capacity429Count.add(1);
    unexpectedErrorRate.add(0);
  } else {
    unexpectedErrorRate.add(1);
  }

  if (!ok) {
    unexpectedErrorRate.add(1);
  }
}
