# PaySplit Backend

A Go-based fintech backend for automated salary splitting, identity verification, payment processing, and double-entry transaction management.

> **Assessment mode:** All payment activity must use provider sandbox/test credentials. This application must never initiate real-money transfers during development or assessment.

## Technology

- Language: Go
- HTTP API: Gin
- Database: Supabase PostgreSQL
- Database driver: pgx
- Payments: Paystack test environment
- Identity verification: provider adapter, pending sandbox-access confirmation
- API contract: OpenAPI
- Deployment: Render (planned)

## Current implementation

- Go API entrypoint with graceful shutdown.
- Environment-based configuration and local .env loading.
- Gin router with liveness and database-readiness endpoints.
- PostgreSQL connection pool using pgx.
- Configuration validation and unit tests.

Authentication, KYC, the split engine, immutable ledger, transfers, webhooks, and scheduler are planned next.

## Project structure

```
.
├── cmd/api/main.go
├── internal/
│   ├── config/
│   │   ├── config.go
│   │   └── config_test.go
│   └── httpapi/router.go
├── migrations/
├── .env.example
├── .gitignore
├── go.mod
└── README.md
```

## Requirements

- Go 1.24 or later
- Supabase project (PostgreSQL)
- Paystack developer account with test keys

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

4. Install dependencies and run tests:

   ```bash
   go mod tidy
   go test ./...
   ```

5. Start the API:

   ```bash
   go run ./cmd/api
   ```

The API listens on port 8080 by default.

## Health endpoints

- GET /health/live - confirms that the process is running.
- GET /health/ready - checks that the database is configured and reachable.
- GET /api/v1/status - returns API name and version.

## Configuration

See .env.example for the environment variable template.

Never commit .env, provider secrets, database passwords, private keys, or production credentials.

## Financial correctness principles

PaySplit will use integer minor units (kobo for NGN), explicit currency codes, deterministic split ordering, idempotent payment operations, and a balanced double-entry ledger. Ledger entries will be immutable; balances will be derived from ledger activity rather than independently edited balance fields.

## Security

- Use sandbox credentials only during this assessment.
- Keep secrets in environment variables, never in source control.
- Do not log authentication tokens, bank details, BVN, NIN, or other sensitive identity data.
- Verify provider webhook signatures before processing events.
- Enforce idempotency and database transaction boundaries around financial operations.

## License

No license has been selected yet.
