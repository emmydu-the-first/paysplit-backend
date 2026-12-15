-- PaySplit salary intake, split execution, transfers, and operational records.

CREATE TABLE IF NOT EXISTS salary_sources (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    provider TEXT NOT NULL,
    bank_code TEXT,
    bank_name TEXT,
    account_number_encrypted TEXT,
    account_number_last4 CHAR(4),
    account_name TEXT,
    provider_account_reference TEXT,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'disabled', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS salary_sources_provider_reference_unique
    ON salary_sources (provider, provider_account_reference)
    WHERE provider_account_reference IS NOT NULL;

CREATE INDEX IF NOT EXISTS salary_sources_user_status_idx
    ON salary_sources (user_id, status);

CREATE TABLE IF NOT EXISTS payins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    wallet_id UUID NOT NULL REFERENCES wallets(id),
    salary_source_id UUID REFERENCES salary_sources(id),
    provider TEXT NOT NULL,
    provider_reference TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'successful', 'failed', 'reversed')),
    description TEXT,
    provider_metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    received_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_reference),
    UNIQUE (user_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS payins_user_created_idx
    ON payins (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS payins_status_created_idx
    ON payins (status, created_at);

CREATE TABLE IF NOT EXISTS execution_cycles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    cycle_key TEXT NOT NULL,
    trigger_type TEXT NOT NULL
        CHECK (trigger_type IN ('scheduled', 'manual', 'payin')),
    source_payin_id UUID REFERENCES payins(id),
    gross_amount_kobo BIGINT NOT NULL CHECK (gross_amount_kobo > 0),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'completed', 'partially_completed', 'failed')),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    failure_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, cycle_key)
);

CREATE INDEX IF NOT EXISTS execution_cycles_status_created_idx
    ON execution_cycles (status, created_at);

CREATE TABLE IF NOT EXISTS split_execution_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    execution_cycle_id UUID NOT NULL REFERENCES execution_cycles(id),
    split_rule_id UUID REFERENCES split_rules(id),
    priority INTEGER NOT NULL,
    destination_type TEXT NOT NULL
        CHECK (destination_type IN ('savings', 'beneficiary', 'wallet')),
    beneficiary_id UUID REFERENCES beneficiaries(id),
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'successful', 'failed', 'skipped')),
    ledger_transaction_id UUID REFERENCES ledger_transactions(id),
    failure_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS split_execution_items_cycle_idx
    ON split_execution_items (execution_cycle_id, priority, created_at);

CREATE TABLE IF NOT EXISTS transfers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    wallet_id UUID NOT NULL REFERENCES wallets(id),
    beneficiary_id UUID REFERENCES beneficiaries(id),
    execution_item_id UUID REFERENCES split_execution_items(id),
    ledger_transaction_id UUID REFERENCES ledger_transactions(id),
    provider TEXT NOT NULL,
    provider_reference TEXT NOT NULL,
    provider_transfer_code TEXT,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'pending', 'processing', 'successful', 'failed', 'reversed')),
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    failure_reason TEXT,
    initiated_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    provider_metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_reference),
    UNIQUE (idempotency_key)
);

CREATE UNIQUE INDEX IF NOT EXISTS transfers_provider_code_unique
    ON transfers (provider, provider_transfer_code)
    WHERE provider_transfer_code IS NOT NULL;

CREATE INDEX IF NOT EXISTS transfers_user_created_idx
    ON transfers (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS transfers_status_created_idx
    ON transfers (status, created_at);

CREATE TABLE IF NOT EXISTS notifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    channel TEXT NOT NULL CHECK (channel IN ('in_app', 'email')),
    notification_type TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    data JSONB NOT NULL DEFAULT '{}'::jsonb,
    read_at TIMESTAMPTZ,
    sent_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS notifications_user_created_idx
    ON notifications (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_user_id UUID REFERENCES users(id),
    action TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id UUID,
    request_id TEXT,
    ip_address INET,
    user_agent TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS audit_logs_actor_created_idx
    ON audit_logs (actor_user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS audit_logs_entity_idx
    ON audit_logs (entity_type, entity_id, created_at DESC);
