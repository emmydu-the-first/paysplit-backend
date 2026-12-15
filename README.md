# PaySplit Backend

A Go-based fintech backend for salary splitting, identity verification, payment processing, and double-entry transaction management. Built for the PaySplit backend-engineering assessment.

> **Sandbox only:** PaySplit is configured to reject live Paystack and Prembly API keys. Do not use real-money credentials or real identity data during this assessment.

## Current implementation

- Gin HTTP API with health checks, graceful shutdown, environment validation, and OpenAPI 3.1 contract.
- Email/password registration and login using bcrypt and short-lived HS256 JWT access tokens.
- Atomic account creation: each new user receives a main wallet and a savings wallet, each linked to a ledger liability account.
- Prembly sandbox adapter for Nigerian BVN and NIN verification plus selfie liveness checks.
- Explicit consent capture for identity, biometric, and bank-account verification. Raw BVN/NIN values and selfie images are not stored by PaySplit.
- Paystack test-mode adapter for payment initialization, bank-account resolution, transfer recipients, transfers, status verification, and HMAC-SHA512 webhook signature verification.
- Idempotent pay-in initialization and webhook event processing. Successful pay-ins are credited through balanced double-entry ledger entries.
- AES-256-GCM encryption for saved beneficiary account numbers. Only the last four digits are returned by the API.
- Beneficiary creation with Paystack account resolution, recipient registration, request idempotency, and safe disable behavior.
- Deterministic split calculation in integer kobo: fixed rules are allocated first; percentage rules use the post-fixed remainder; percentage totals over 100% are rejected; largest-remainder rounding is used when percentage rules total exactly 100%.
- Authenticated split-rule creation, listing, deletion, and preview endpoints.
- KYC-gated transfers with wallet-balance checks, idempotency, ledger reservation, reversal entries for failed or reversed transfers, and transaction history endpoints.
- Database protections that prevent unbalanced ledger transactions from being posted and prevent mutation of posted transactions or entries.
- GitHub Actions workflow for Go tests and static analysis.

## Remaining milestones

The current repository is a working backend foundation, not the finished assessment submission. Remaining work includes the automatic monthly scheduler and missed-run recovery, full salary split execution orchestration, transaction history and statements, notifications, KYC tier limits, reconciliation jobs, deployment, and an end-to-end sandbox demo. Provider credentials and Supabase migrations still need to be configured and exercised against the user's sandbox accounts.

## Technology

- **Language:** Go
- **HTTP:** Gin
- **Database:** Supabase PostgreSQL
- **Payments:** Paystack test mode
- **Identity verification:** Prembly sandbox
- **Authentication:** bcrypt + JWT
- **Ledger:** PostgreSQL double-entry journal
- **API contract:** OpenAPI 3.1
- **CI:** GitHub Actions

## Repository layout

```
.
├── cmd/api/main.go
├── internal/
│   ├── auth/
│   ├── config/
│   ├── encryption/
│   ├── httpapi/
│   ├── kyc/
│   ├── providers/
│   │   ├── payments/
│   │   ├── paystack/
│   │   ├── prembly/
│   │   └── verification/
│   └── split/
├── migrations/
│   ├── 001_initial_schema.sql
│   └── 002_payments_and_execution.sql
├── openapi/openapi.yaml
├── .github/workflows/ci.yml
├── .env.example
├── go.mod
└── README.md
```

## Requirements

- Go 1.24 or newer
- A Supabase PostgreSQL project
- Paystack developer account with a **test** secret key beginning with `sk_test_`
- Prembly developer account with a **sandbox** secret key beginning with `test_sk_`

## Local setup

1. Clone the repository and enter the project directory.

   ```bash
   git clone https://github.com/emmydu-the-first/paysplit-backend.git
   cd paysplit-backend
   ```

2. Copy the environment template.

   ```bash
   cp .env.example .env
   ```

3. Set `DATABASE_URL` using the connection string from Supabase Dashboard → Project Settings → Database. Keep the database password private.

4. Set the provider sandbox credentials:
   - `PAYSTACK_SECRET_KEY`: test key only (`sk_test_...`).
   - `PREMBLY_API_KEY`: sandbox key only (`test_sk_...`).
   - `PREMBLY_BASE_URL`: normally `https://api.prembly.com`.

5. Generate an AES-256 key for beneficiary account encryption and place its Base64 value in `BENEFICIARY_ENCRYPTION_KEY`.

   ```bash
   openssl rand -base64 32
   ```

6. Set a private JWT secret of at least 32 characters in `JWT_SECRET`. Do not use the development fallback in production.

7. Apply the SQL files in `migrations/` in numerical order using the Supabase SQL Editor. Apply each migration once, and review the SQL before execution.

8. Install dependencies and run tests.

   ```bash
   go mod tidy
   go test -race ./...
   go vet ./...
   ```

9. Start the API.

   ```bash
   go run ./cmd/api
   ```

The API listens on `http://localhost:8080` by default.

## API endpoints

All routes under `/api/v1` except the status and health endpoints require authentication where noted.

### Health and status

- `GET /health/live`
- `GET /health/ready`
- `GET /api/v1/status`

### Authentication

- `POST /api/v1/auth/register`
- `POST /api/v1/auth/login`
- `GET /api/v1/auth/me` — requires `Authorization: Bearer <token>`

### KYC

- `POST /api/v1/kyc/identity` — BVN or NIN; requires `consent: true`.
- `POST /api/v1/kyc/liveness` — selfie image; requires `consent: true`.
- `GET /api/v1/kyc/status`

A user is considered KYC-complete only after one identity verification (BVN or NIN) and a liveness check are both verified. Transfers are blocked until then.

### Beneficiaries

- `GET /api/v1/beneficiaries`
- `POST /api/v1/beneficiaries` — requires an `Idempotency-Key` header and `consent: true`.
- `DELETE /api/v1/beneficiaries/{id}` — disables the beneficiary and deactivates rules that use it.

### Split rules

- `GET /api/v1/split-rules`
- `POST /api/v1/split-rules`
- `DELETE /api/v1/split-rules/{id}`
- `POST /api/v1/split-rules/preview`

### Payments and transfers

- `POST /api/v1/payments/payins` — initialize a Paystack test-mode pay-in; requires an `Idempotency-Key` header.
- `GET /api/v1/payments/payins` — list recent pay-ins.
- `POST /api/v1/transfers` — disburse to a verified beneficiary; requires KYC completion and an `Idempotency-Key` header.
- `GET /api/v1/transfers` — list recent transfers.
- `POST /webhooks/paystack` — public webhook endpoint. It verifies the raw request body against the `x-paystack-signature` header before processing.

See `openapi/openapi.yaml` for request and response schemas.

## Financial and security rules

- Store money as integer minor units: kobo for NGN. Do not use floating-point values for money.
- All ledger transactions must balance debits and credits before posting.
- Posted ledger transactions and entries are immutable. Corrections use a separate reversal transaction.
- Wallet balances are derived from posted ledger entries, not mutable balance columns.
- Pay-in and transfer requests use idempotency keys. Webhook events are signature-verified and deduplicated.
- Transfers reserve wallet funds in the ledger before the provider call. Failed or reversed transfers create a separate reversing journal.
- KYC and bank-account checks require explicit consent.
- Raw BVN/NIN values, selfie images, full bank account numbers, access tokens, and secret keys must never be written to application logs.
- Beneficiary account numbers are encrypted at rest with AES-256-GCM. The encryption key must be backed up securely; losing it makes stored beneficiary numbers unrecoverable.
- The API rejects live Paystack and Prembly keys to keep assessment activity in sandbox mode.

## Paystack transfer access caveat

Paystack's documentation describes test-mode transfers, but also states that transfer functionality is restricted to registered businesses. Transfer access must be confirmed with the connected Paystack account. If the account cannot initiate sandbox transfers, the adapter remains in place but the end-to-end disbursement demo cannot be claimed complete.

## Sandbox testing

Use provider-issued sandbox test data only. Do not submit a real BVN, NIN, selfie, bank account, or live payment credential to a sandbox workflow. Prembly's sandbox responses are simulated test results, not real identity confirmation.

## Deployment

The service can be deployed to a Go-compatible host such as Render. Configure the environment variables in the hosting dashboard; never commit `.env` or real credentials. Configure the Paystack webhook URL as:

```
https://YOUR_DEPLOYED_HOST/webhooks/paystack
```

Set `APP_ENV=production`, a unique `JWT_SECRET`, `DATABASE_URL`, `BENEFICIARY_ENCRYPTION_KEY`, and sandbox-only provider keys. The service will refuse to start with a placeholder JWT secret or live provider key.
