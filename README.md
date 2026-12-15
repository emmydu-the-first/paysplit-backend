# PaySplit Backend

A Go-based fintech backend for automated salary splitting, identity verification, payment processing, and double-entry transaction management.

> **Assessment mode:** All payment activity must use provider sandbox/test credentials. This application must never initiate real-money transfers during development or assessment.

## Technology

- Language: Go
- HTTP API: Gin
- Database: Supabase PostgreSQL
- Database driver: pgx
- Payments: Paystack test environment
- Identity verification: Prembly sandbox for BVN, NIN, and selfie liveness
- API contract: OpenAPI
- Deployment: Render (planned)

## Current implementation

- Go API entrypoint with graceful shutdown.
- Environment-based configuration and local .env loading.
- Gin router with liveness and database-readiness endpoints.
- PostgreSQL connection pool using pgx.
- Configuration validation and HTTP route unit tests.
- Authenticated split-rule creation, listing, deletion, and preview endpoints.
- Prembly sandbox adapter for BVN/NIN verification and selfie liveness, with normalized results and explicit consent recording.
- Paystack test-mode adapter for pay-ins, bank-account resolution, transfer recipients, transfers, status verification, and raw-body webhook signature verification.
- Idempotent pay-in initialization and signed webhook handling that posts successful deposits through balanced double-entry ledger entries.
- Deterministic split calculation using integer kobo, fixed-first allocation, percentage allocation against the post-fixed remainder, stable priority ordering, and largest-remainder rounding when percentage rules total 100%.
- Initial SQL migrations for KYC, wallets, split rules, pay-ins, transfers, execution cycles, audit logs, and the financial ledger.
- OpenAPI 3.1 contract for the currently implemented endpoints.
- GitHub Actions CI running race-enabled tests and static analysis.

Authentication, provider integrations, ledger posting services, transfer orchestration, webhook processing, and scheduler are the next implementation milestones.

## Project structure

```
.
├── cmd/api/main.go
├── internal/
│   ├── kyc/service.go
│   ├── providers/
│   │   ├── payments/provider.go
│   │   ├── paystack/client.go
│   │   ├── paystack/client_test.go
│   │   ├── prembly/client.go
│   │   └── verification/provider.go
│   ├── auth/
│   │   ├── middleware.go
│   │   ├── service.go
│   │   └── service_test.go
│   ├── config/
│   │   ├── config.go
│   │   └── config_test.go
│   ├── httpapi/
│   │   ├── auth_handler.go
│   │   ├── router.go
│   │   ├── router_test.go
│   │   └── split_handler.go
│   └── split/
│       ├── engine.go
│       └── engine_test.go
├── migrations/
│   ├── 001_initial_schema.sql
│   └── 002_payments_and_execution.sql
├── openapi/openapi.yaml
├── .github/workflows/ci.yml
├── .env.example
├── .gitignore
├── go.mod
└── README.md
```

## Requirements

- Go 1.24 or later
- Supabase project (PostgreSQL)
- Paystack developer account with a test secret key (sk_test_...)
- Prembly developer account with a sandbox secret key (test_sk_...)

## Local setup

1. Clone the repository:

   ```bash
   git clone https://github.com/emmydu-the-first/paysplit-backend.git
   cd paysplit-backend
   ```

2. Create your local environment file:

   ```bash
   cp .env.example .env
   ```

3. Set DATABASE_URL in .env using the connection string from Supabase Dashboard -> Project Settings -> Database. Keep the database password private. For hosted environments, select the Supabase connection option supported by the host's network.

4. Apply the SQL files in migrations/ in numerical order using the Supabase SQL Editor. Do not apply a migration twice unless it is explicitly written to be safely repeatable.

5. Add your Prembly sandbox key to PREMBLY_API_KEY in .env. Never use a live key during this assessment.

6. Install dependencies and run tests:

   ```bash
   go mod tidy
   go test ./...
   ```

7. Start the API:

   ```bash
   go run ./cmd/api
   ```

The API listens on port 8080 by default.

## Authentication endpoints

- POST /api/v1/auth/register - create an account, main wallet, savings wallet, and associated ledger accounts.
- POST /api/v1/auth/login - verify credentials and issue a JWT access token.
- GET /api/v1/auth/me - return the authenticated user. Send the token as `Authorization: Bearer <token>`.
- GET /api/v1/split-rules - list the user's rules.
- POST /api/v1/split-rules - create a fixed or percentage rule.
- DELETE /api/v1/split-rules/{id} - delete a rule.
- POST /api/v1/split-rules/preview - preview active rules against a gross amount in kobo.
- POST /api/v1/payments/payins - initialize a Paystack test-mode pay-in; include an Idempotency-Key header.
- POST /webhooks/paystack - receive signed Paystack webhook events; this endpoint is public and verifies the raw-body HMAC signature.
- POST /api/v1/kyc/identity - verify a BVN or NIN; request consent is required.
- POST /api/v1/kyc/liveness - check a selfie image; request consent is required.
- GET /api/v1/kyc/status - report identity, liveness, and overall KYC completion.

Passwords are hashed with bcrypt. Access tokens are signed with HS256 and expire after the configured JWT_ACCESS_TOKEN_TTL. Production must set its own JWT_SECRET (at least 32 characters); never use the development fallback in production.

## Health endpoints

- GET /health/live - confirms that the process is running.
- GET /health/ready - checks that the database is configured and reachable.
- GET /api/v1/status - returns API name and version.

## Configuration

See .env.example for the environment variable template.

Never commit .env, provider secrets, database passwords, private keys, or production credentials.

## Paystack sandbox notes

Pay-in initialization is wired to the test API. The webhook handler verifies the raw body signature before accepting events and credits the main wallet only through a balanced ledger transaction. Paystack's test documentation describes test transfers using test bank details; however, Paystack also documents that transfer access is restricted to registered businesses. We will verify transfer access against the connected sandbox account before treating disbursements as complete.

## Split calculation policy

- All money values are integer kobo; floating-point arithmetic is not used.
- Fixed rules are summed and allocated first.
- Percentage rules are calculated against the amount remaining after fixed allocations.
- Rules are returned in ascending priority order; ties are resolved by rule ID.
- Percentage totals above 100% and fixed allocations above the available amount are rejected.
- If percentage rules total exactly 100%, leftover kobo from rounding is distributed using the largest-remainder method. If they total less than 100%, the unallocated remainder stays in the main wallet.

## Financial correctness principles

The database schema uses explicit currency codes, idempotency records, and a double-entry ledger. A ledger transaction cannot be posted unless its debit and credit totals balance and its entries use matching currencies. Posted ledger transactions and their entries are immutable; corrections must use a separate reversal transaction. Wallet balances will be derived from ledger activity rather than independently edited balance fields.

## Security

- Use sandbox credentials only during this assessment.
- Keep secrets in environment variables, never in source control.
- Do not log authentication tokens, bank details, BVN, NIN, selfie images, or other sensitive identity data.
- PaySplit does not persist raw BVN/NIN numbers or selfie images; it stores normalized verification status and consent metadata.
- Verify provider webhook signatures before processing events.
- Enforce idempotency and database transaction boundaries around financial operations.

## License

No license has been selected yet.
