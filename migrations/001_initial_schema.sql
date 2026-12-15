-- PaySplit initial financial-domain schema.
-- Amounts are stored as integer kobo; never use floating-point money values.
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    full_name TEXT NOT NULL,
    phone_number TEXT,
    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'suspended', 'closed')),
    email_verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS users_email_unique
    ON users (lower(email));

CREATE TABLE IF NOT EXISTS kyc_verifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    provider TEXT NOT NULL,
    provider_reference TEXT,
    verification_type TEXT NOT NULL
        CHECK (verification_type IN ('nin', 'bvn', 'identity', 'liveness')),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'verified', 'rejected', 'failed', 'expired')),
    provider_status TEXT,
    failure_reason TEXT,
    submitted_at TIMESTAMPTZ,
    verified_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS kyc_verifications_user_status_idx
    ON kyc_verifications (user_id, status);

CREATE UNIQUE INDEX IF NOT EXISTS kyc_provider_reference_unique
    ON kyc_verifications (provider, provider_reference)
    WHERE provider_reference IS NOT NULL;

CREATE TABLE IF NOT EXISTS wallets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    wallet_type TEXT NOT NULL DEFAULT 'main'
        CHECK (wallet_type IN ('main', 'savings')),
    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'frozen', 'closed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, currency, wallet_type)
);

CREATE TABLE IF NOT EXISTS beneficiaries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    bank_code TEXT NOT NULL,
    bank_name TEXT,
    account_number_encrypted TEXT NOT NULL,
    account_number_last4 CHAR(4) NOT NULL,
    account_name TEXT NOT NULL,
    provider_recipient_code TEXT,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'verified', 'disabled')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS beneficiaries_user_idx ON beneficiaries (user_id);

CREATE TABLE IF NOT EXISTS split_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    destination_type TEXT NOT NULL
        CHECK (destination_type IN ('savings', 'beneficiary', 'wallet')),
    beneficiary_id UUID REFERENCES beneficiaries(id),
    amount_type TEXT NOT NULL
        CHECK (amount_type IN ('fixed', 'percentage')),
    fixed_amount_kobo BIGINT,
    percentage_basis_points INTEGER,
    priority INTEGER NOT NULL DEFAULT 100,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (
        (amount_type = 'fixed'
            AND fixed_amount_kobo > 0
            AND percentage_basis_points IS NULL)
        OR
        (amount_type = 'percentage'
            AND percentage_basis_points BETWEEN 1 AND 10000
            AND fixed_amount_kobo IS NULL)
    ),
    CHECK (
        (destination_type = 'beneficiary' AND beneficiary_id IS NOT NULL)
        OR
        (destination_type <> 'beneficiary' AND beneficiary_id IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS split_rules_user_priority_idx
    ON split_rules (user_id, is_active, priority, created_at);

CREATE TABLE IF NOT EXISTS ledger_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_user_id UUID REFERENCES users(id),
    account_code TEXT NOT NULL UNIQUE,
    account_name TEXT NOT NULL,
    account_type TEXT NOT NULL
        CHECK (account_type IN ('asset', 'liability', 'equity', 'revenue', 'expense')),
    normal_balance TEXT NOT NULL
        CHECK (normal_balance IN ('debit', 'credit')),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    is_system BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS ledger_accounts_owner_idx
    ON ledger_accounts (owner_user_id, currency);

CREATE TABLE IF NOT EXISTS ledger_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    transaction_type TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'posted', 'reversed')),
    currency CHAR(3) NOT NULL DEFAULT 'NGN',
    reference TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    idempotency_key TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    posted_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS ledger_transactions_idempotency_unique
    ON ledger_transactions (idempotency_key)
    WHERE idempotency_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS ledger_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    transaction_id UUID NOT NULL REFERENCES ledger_transactions(id),
    account_id UUID NOT NULL REFERENCES ledger_accounts(id),
    direction TEXT NOT NULL CHECK (direction IN ('debit', 'credit')),
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS ledger_entries_transaction_idx
    ON ledger_entries (transaction_id);

CREATE INDEX IF NOT EXISTS ledger_entries_account_idx
    ON ledger_entries (account_id, created_at);

CREATE TABLE IF NOT EXISTS idempotency_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID REFERENCES users(id),
    key TEXT NOT NULL,
    operation TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    response_status INTEGER,
    response_body JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ,
    UNIQUE (user_id, operation, key)
);

CREATE TABLE IF NOT EXISTS webhook_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider TEXT NOT NULL,
    provider_event_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    signature_valid BOOLEAN NOT NULL DEFAULT false,
    processing_status TEXT NOT NULL DEFAULT 'received'
        CHECK (processing_status IN ('received', 'processing', 'processed', 'failed', 'ignored')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ,
    last_error TEXT,
    UNIQUE (provider, provider_event_id)
);

CREATE INDEX IF NOT EXISTS webhook_events_status_received_idx
    ON webhook_events (processing_status, received_at);

-- Posted ledger entries are immutable. Corrections must be made with a
-- separate reversing transaction rather than editing historical entries.
CREATE OR REPLACE FUNCTION prevent_posted_ledger_entry_mutation()
RETURNS TRIGGER AS $$
DECLARE
    current_status TEXT;
    target_transaction_id UUID;
BEGIN
    target_transaction_id := COALESCE(OLD.transaction_id, NEW.transaction_id);

    SELECT status INTO current_status
    FROM ledger_transactions
    WHERE id = target_transaction_id;

    IF current_status IN ('posted', 'reversed') THEN
        RAISE EXCEPTION 'entries belonging to a posted or reversed ledger transaction are immutable';
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS ledger_entries_immutable ON ledger_entries;
CREATE TRIGGER ledger_entries_immutable
    BEFORE UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW EXECUTE FUNCTION prevent_posted_ledger_entry_mutation();
