package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func TestIssueTokenContainsExpectedClaims(t *testing.T) {
	service := NewService(nil, "a-test-secret-that-is-long-enough-for-hmac", "paysplit-test", 15*time.Minute)
	tokenString, err := service.issueToken("user-123")
	if err != nil {
		t.Fatalf("issueToken() error = %v", err)
	}

	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (any, error) {
		return []byte("a-test-secret-that-is-long-enough-for-hmac"), nil
	}, jwt.WithIssuer("paysplit-test"))
	if err != nil {
		t.Fatalf("ParseWithClaims() error = %v", err)
	}
	if !token.Valid || claims.Subject != "user-123" || claims.Issuer != "paysplit-test" {
		t.Fatalf("unexpected token claims: valid=%v subject=%q issuer=%q", token.Valid, claims.Subject, claims.Issuer)
	}
	if claims.ExpiresAt == nil || time.Until(claims.ExpiresAt.Time) <= 0 {
		t.Fatal("token should have a future expiration")
	}
}

func TestMiddlewareRejectsMissingBearerToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := NewService(nil, "a-test-secret-that-is-long-enough-for-hmac", "paysplit-test", time.Minute)
	router := gin.New()
	router.GET("/private", service.Middleware(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/private", nil)
	router.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestMiddlewareAcceptsValidBearerToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := NewService(nil, "a-test-secret-that-is-long-enough-for-hmac", "paysplit-test", time.Minute)
	token, err := service.issueToken("user-456")
	if err != nil {
		t.Fatalf("issueToken() error = %v", err)
	}
	router := gin.New()
	router.GET("/private", service.Middleware(), func(c *gin.Context) {
		if got, _ := c.Get(ContextUserID); got != "user-456" {
			t.Errorf("context user ID = %v, want user-456", got)
		}
		c.Status(http.StatusNoContent)
	})

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/private", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
}
