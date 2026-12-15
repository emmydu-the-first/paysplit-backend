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
    consent_obtained BOOLEAN NOT NULL DEFAULT false,
    consent_recorded_at TIMESTAMPTZ,
    submitted_at TIMESTAMPTZ,
    verified_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS kyc_verifications_user_status_idx
    ON kyc_verifications (user_id, status);

CREATE INDEX IF NOT EXISTS kyc_provider_reference_idx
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
    consent_obtained BOOLEAN NOT NULL DEFAULT false,
    consent_recorded_at TIMESTAMPTZ,
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    provider_recipient_code TEXT,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'verified', 'disabled', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, idempotency_key)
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
            AND fixed_amount_kobo IS NOT NULL
            AND fixed_amount_kobo > 0
            AND percentage_basis_points IS NULL)
        OR
        (amount_type = 'percentage'
            AND percentage_basis_points IS NOT NULL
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

INSERT INTO ledger_accounts
    (owner_user_id, account_code, account_name, account_type, normal_balance, currency, is_system)
VALUES
    (NULL, 'system:paystack:clearing:NGN', 'Paystack clearing account (NGN)', 'asset', 'debit', 'NGN', true)
ON CONFLICT (account_code) DO NOTHING;

ALTER TABLE wallets
    ADD COLUMN IF NOT EXISTS ledger_account_id UUID UNIQUE
    REFERENCES ledger_accounts(id);

CREATE TABLE IF NOT EXISTS ledger_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    transaction_type TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'posted')),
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
    processing_started_at TIMESTAMPTZ,
    processed_at TIMESTAMPTZ,
    last_error TEXT,
    UNIQUE (provider, provider_event_id)
);

CREATE INDEX IF NOT EXISTS webhook_events_status_received_idx
    ON webhook_events (processing_status, received_at);

-- Posted ledger entries are immutable. Corrections must be made with a
-- separate reversing transaction rather than editing historical entries.
CREATE OR REPLACE FUNCTION prevent_posted_ledger_entry_mutation()
RETURNS TRIGGER AS $function$
DECLARE
    current_status TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        SELECT status INTO current_status
        FROM ledger_transactions
        WHERE id = OLD.transaction_id
        FOR UPDATE;
        IF current_status = 'posted' THEN
            RAISE EXCEPTION 'entries belonging to a posted ledger transaction are immutable';
        END IF;
        RETURN OLD;
    ELSIF TG_OP = 'UPDATE' THEN
        PERFORM 1
        FROM ledger_transactions
        WHERE id IN (OLD.transaction_id, NEW.transaction_id)
        ORDER BY id
        FOR UPDATE;

        IF EXISTS (
            SELECT 1 FROM ledger_transactions
            WHERE id IN (OLD.transaction_id, NEW.transaction_id)
              AND status = 'posted'
        ) THEN
            RAISE EXCEPTION 'entries belonging to a posted ledger transaction are immutable';
        END IF;
        RETURN NEW;
    ELSE
        SELECT status INTO current_status
        FROM ledger_transactions
        WHERE id = NEW.transaction_id
        FOR UPDATE;
        IF current_status = 'posted' THEN
            RAISE EXCEPTION 'entries belonging to a posted ledger transaction are immutable';
        END IF;
        RETURN NEW;
    END IF;
END;
$function$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS ledger_entries_immutable ON ledger_entries;
CREATE TRIGGER ledger_entries_immutable
    BEFORE INSERT OR UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW EXECUTE FUNCTION prevent_posted_ledger_entry_mutation();

-- A ledger transaction can only be posted when it has at least two entries
-- and total debits equal total credits in its currency.
CREATE OR REPLACE FUNCTION validate_ledger_transaction_posting()
RETURNS TRIGGER AS $function$
DECLARE
    entry_count BIGINT;
    debit_total NUMERIC;
    credit_total NUMERIC;
    currency_mismatch_count BIGINT;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'draft' THEN
            RAISE EXCEPTION 'ledger transactions must be created in draft status';
        END IF;
        RETURN NEW;
    END IF;

    IF OLD.status = 'posted' THEN
        RAISE EXCEPTION 'posted ledger transactions are immutable; create a separate reversal transaction';
    END IF;

    IF NEW.status = 'posted' AND OLD.status = 'draft' THEN
        SELECT
            COUNT(*),
            COALESCE(SUM(amount_kobo) FILTER (WHERE direction = 'debit'), 0),
            COALESCE(SUM(amount_kobo) FILTER (WHERE direction = 'credit'), 0),
            COUNT(*) FILTER (WHERE account.currency <> NEW.currency)
        INTO entry_count, debit_total, credit_total, currency_mismatch_count
        FROM ledger_entries AS entry
        JOIN ledger_accounts AS account ON account.id = entry.account_id
        WHERE entry.transaction_id = NEW.id;

        IF entry_count < 2 THEN
            RAISE EXCEPTION 'a ledger transaction requires at least two entries';
        END IF;
        IF debit_total <> credit_total THEN
            RAISE EXCEPTION 'ledger transaction is not balanced: debits %, credits %', debit_total, credit_total;
        END IF;
        IF currency_mismatch_count > 0 THEN
            RAISE EXCEPTION 'ledger entry account currency must match transaction currency';
        END IF;
        NEW.posted_at := COALESCE(NEW.posted_at, now());
    END IF;
    RETURN NEW;
END;
$function$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS ledger_transaction_must_balance ON ledger_transactions;
CREATE TRIGGER ledger_transaction_must_balance
    BEFORE INSERT OR UPDATE ON ledger_transactions
    FOR EACH ROW EXECUTE FUNCTION validate_ledger_transaction_posting();
