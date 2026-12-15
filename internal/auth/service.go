package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrEmailExists        = errors.New("an account with this email already exists")
	ErrInvalidCredentials = errors.New("email or password is incorrect")
	ErrAccountUnavailable = errors.New("account is unavailable")
)

type User struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	FullName  string `json:"full_name"`
	Status    string `json:"status"`
}

type Service struct {
	db        *pgxpool.Pool
	secret    []byte
	issuer    string
	tokenTTL  time.Duration
}

func NewService(db *pgxpool.Pool, secret, issuer string, tokenTTL time.Duration) *Service {
	return &Service{
		db: db, secret: []byte(secret), issuer: issuer, tokenTTL: tokenTTL,
	}
}

func (s *Service) Register(ctx context.Context, email, fullName, password string) (User, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	fullName = strings.TrimSpace(fullName)

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, "", fmt.Errorf("hash password: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, "", fmt.Errorf("begin registration: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var user User
	err = tx.QueryRow(ctx, `
		INSERT INTO users (email, password_hash, full_name)
		VALUES ($1, $2, $3)
		RETURNING id::text, email, full_name, status
	`, email, string(passwordHash), fullName).Scan(
		&user.ID, &user.Email, &user.FullName, &user.Status,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_unique" {
			return User{}, "", ErrEmailExists
		}
		return User{}, "", fmt.Errorf("create user: %w", err)
	}

	for _, walletType := range []string{"main", "savings"} {
		var walletID string
		err = tx.QueryRow(ctx, `
			INSERT INTO wallets (user_id, currency, wallet_type)
			VALUES ($1::text::uuid, 'NGN', $2)
			RETURNING id::text
		`, user.ID, walletType).Scan(&walletID)
		if err != nil {
			return User{}, "", fmt.Errorf("create %s wallet: %w", walletType, err)
		}

		accountCode := "user:" + user.ID + ":wallet:" + walletType + ":NGN"
		accountName := user.FullName + " " + walletType + " wallet"
		var ledgerAccountID string
		err = tx.QueryRow(ctx, `
			INSERT INTO ledger_accounts
				(owner_user_id, account_code, account_name, account_type, normal_balance, currency)
			VALUES ($1::text::uuid, $2, $3, 'liability', 'credit', 'NGN')
			RETURNING id::text
		`, user.ID, accountCode, accountName).Scan(&ledgerAccountID)
		if err != nil {
			return User{}, "", fmt.Errorf("create %s ledger account: %w", walletType, err)
		}

		_, err = tx.Exec(ctx, `
			UPDATE wallets SET ledger_account_id = $1::text::uuid WHERE id = $2::text::uuid
		`, ledgerAccountID, walletID)
		if err != nil {
			return User{}, "", fmt.Errorf("link %s wallet to ledger: %w", walletType, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, "", fmt.Errorf("commit registration: %w", err)
	}

	token, err := s.issueToken(user.ID)
	if err != nil {
		return User{}, "", err
	}
	return user, token, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (User, string, error) {
	var user User
	var passwordHash string
	err := s.db.QueryRow(ctx, `
		SELECT id::text, email, full_name, status, password_hash
		FROM users
		WHERE lower(email) = lower($1)
	`, strings.TrimSpace(email)).Scan(
		&user.ID, &user.Email, &user.FullName, &user.Status, &passwordHash,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrInvalidCredentials
	}
	if err != nil {
		return User{}, "", fmt.Errorf("load user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil {
		return User{}, "", ErrInvalidCredentials
	}
	if user.Status != "active" {
		return User{}, "", ErrAccountUnavailable
	}

	token, err := s.issueToken(user.ID)
	if err != nil {
		return User{}, "", err
	}
	return user, token, nil
}

func (s *Service) issueToken(userID string) (string, error) {
	now := time.Now()
	claims := jwt.RegisteredClaims{
		Issuer:    s.issuer,
		Subject:   userID,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(s.tokenTTL)),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("sign access token: %w", err)
	}
	return signed, nil
}
