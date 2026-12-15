package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/auth"
	"github.com/emmydu-the-first/paysplit-backend/internal/split"
)

type SplitHandler struct {
	db *pgxpool.Pool
}

type createSplitRuleRequest struct {
	Name                  string  `json:"name" binding:"required"`
	DestinationType       string  `json:"destination_type" binding:"required"`
	BeneficiaryID         *string `json:"beneficiary_id"`
	AmountType            string  `json:"amount_type" binding:"required"`
	FixedAmountKobo       *int64  `json:"fixed_amount_kobo"`
	PercentageBasisPoints *int64  `json:"percentage_basis_points"`
	Priority              *int    `json:"priority"`
}

type splitRuleResponse struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	DestinationType       string `json:"destination_type"`
	BeneficiaryID         string `json:"beneficiary_id,omitempty"`
	AmountType            string `json:"amount_type"`
	FixedAmountKobo       int64  `json:"fixed_amount_kobo,omitempty"`
	PercentageBasisPoints int64  `json:"percentage_basis_points,omitempty"`
	Priority              int    `json:"priority"`
	IsActive              bool   `json:"is_active"`
}

func NewSplitHandler(db *pgxpool.Pool) *SplitHandler {
	return &SplitHandler{db: db}
}

func (h *SplitHandler) List(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT id::text, name, destination_type, COALESCE(beneficiary_id::text, ''),
		       amount_type, COALESCE(fixed_amount_kobo, 0),
		       COALESCE(percentage_basis_points, 0), priority, is_active
		FROM split_rules
		WHERE user_id::text = $1
		ORDER BY priority ASC, created_at ASC, id ASC
	`, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load split rules"})
		return
	}
	defer rows.Close()

	rules := make([]splitRuleResponse, 0)
	for rows.Next() {
		var rule splitRuleResponse
		if err := rows.Scan(
			&rule.ID, &rule.Name, &rule.DestinationType, &rule.BeneficiaryID,
			&rule.AmountType, &rule.FixedAmountKobo, &rule.PercentageBasisPoints,
			&rule.Priority, &rule.IsActive,
		); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read split rules"})
			return
		}
		rules = append(rules, rule)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read split rules"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rules": rules})
}

func (h *SplitHandler) Create(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	var request createSplitRuleRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid split rule request"})
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if len(request.Name) < 2 || len(request.Name) > 80 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name must be between 2 and 80 characters"})
		return
	}
	priority := 100
	if request.Priority != nil {
		priority = *request.Priority
	}
	if priority < 0 || priority > 1000000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "priority must be between 0 and 1000000"})
		return
	}

	var fixedAmount any
	var percentageBasisPoints any
	switch request.AmountType {
	case string(split.AmountFixed):
		if request.FixedAmountKobo == nil || *request.FixedAmountKobo <= 0 || request.PercentageBasisPoints != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "fixed rules require a positive fixed_amount_kobo only"})
			return
		}
		fixedAmount = *request.FixedAmountKobo
	case string(split.AmountPercentage):
		if request.PercentageBasisPoints == nil || *request.PercentageBasisPoints < 1 || *request.PercentageBasisPoints > 10000 || request.FixedAmountKobo != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "percentage rules require percentage_basis_points from 1 to 10000 only"})
			return
		}
		percentageBasisPoints = int32(*request.PercentageBasisPoints)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount_type must be fixed or percentage"})
		return
	}

	var beneficiaryID any
	switch request.DestinationType {
	case "beneficiary":
		if request.BeneficiaryID == nil || strings.TrimSpace(*request.BeneficiaryID) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "beneficiary_id is required for beneficiary destinations"})
			return
		}
		var exists bool
		err := h.db.QueryRow(c.Request.Context(), `
			SELECT EXISTS (
				SELECT 1 FROM beneficiaries
				WHERE id::text = $1 AND user_id::text = $2 AND status = 'verified'
			)
		`, strings.TrimSpace(*request.BeneficiaryID), userID).Scan(&exists)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not validate beneficiary"})
			return
		}
		if !exists {
			c.JSON(http.StatusBadRequest, gin.H{"error": "beneficiary was not found or is not verified"})
			return
		}
		beneficiaryID = strings.TrimSpace(*request.BeneficiaryID)
	case "savings", "wallet":
		if request.BeneficiaryID != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "beneficiary_id is only valid for beneficiary destinations"})
			return
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "destination_type must be savings, beneficiary, or wallet"})
		return
	}

	tx, err := h.db.BeginTx(c.Request.Context(), pgx.TxOptions{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not start split rule creation"})
		return
	}
	defer func() { _ = tx.Rollback(c.Request.Context()) }()

	// Serialize rule creation per user so two simultaneous percentage-rule
	// requests cannot both pass the 100% aggregate limit.
	var lockedUserID string
	if err := tx.QueryRow(c.Request.Context(), `
		SELECT id::text FROM users WHERE id::text = $1 FOR UPDATE
	`, userID).Scan(&lockedUserID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not validate account"})
		return
	}
	if request.AmountType == string(split.AmountPercentage) {
		var existingBasisPoints int64
		if err := tx.QueryRow(c.Request.Context(), `
			SELECT COALESCE(SUM(percentage_basis_points), 0)
			FROM split_rules
			WHERE user_id::text = $1 AND is_active = true
		`, userID).Scan(&existingBasisPoints); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not validate percentage rules"})
			return
		}
		if existingBasisPoints+*request.PercentageBasisPoints > 10000 {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "active percentage rules cannot exceed 100 percent"})
			return
		}
	}

	var rule splitRuleResponse
	err = tx.QueryRow(c.Request.Context(), `
		INSERT INTO split_rules
			(user_id, name, destination_type, beneficiary_id, amount_type,
			 fixed_amount_kobo, percentage_basis_points, priority)
		VALUES ($1::text::uuid, $2, $3, $4::text::uuid, $5, $6, $7, $8)
		RETURNING id::text, name, destination_type, COALESCE(beneficiary_id::text, ''),
		          amount_type, COALESCE(fixed_amount_kobo, 0),
		          COALESCE(percentage_basis_points, 0), priority, is_active
	`, userID, request.Name, request.DestinationType, beneficiaryID,
		request.AmountType, fixedAmount, percentageBasisPoints, priority).Scan(
		&rule.ID, &rule.Name, &rule.DestinationType, &rule.BeneficiaryID,
		&rule.AmountType, &rule.FixedAmountKobo, &rule.PercentageBasisPoints,
		&rule.Priority, &rule.IsActive,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create split rule"})
		return
	}
	if err := tx.Commit(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save split rule"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"rule": rule})
}

func (h *SplitHandler) Delete(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	ruleID := strings.TrimSpace(c.Param("id"))
	if ruleID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "split rule ID is required"})
		return
	}
	tag, err := h.db.Exec(c.Request.Context(), `
		DELETE FROM split_rules WHERE id::text = $1 AND user_id::text = $2
	`, ruleID, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete split rule"})
		return
	}
	if tag.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "split rule not found"})
		return
	}
	c.Status(http.StatusNoContent)
}

type previewSplitRequest struct {
	GrossAmountKobo int64 `json:"gross_amount_kobo" binding:"required"`
}

func (h *SplitHandler) Preview(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	var request previewSplitRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.GrossAmountKobo <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "gross_amount_kobo must be greater than zero"})
		return
	}
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT id::text, priority, amount_type,
		       COALESCE(fixed_amount_kobo, 0),
		       COALESCE(percentage_basis_points, 0)
		FROM split_rules
		WHERE user_id::text = $1 AND is_active = true
		ORDER BY priority ASC, created_at ASC, id ASC
	`, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load active split rules"})
		return
	}
	defer rows.Close()

	rules := make([]split.Rule, 0)
	for rows.Next() {
		var rule split.Rule
		if err := rows.Scan(&rule.ID, &rule.Priority, &rule.AmountType, &rule.FixedAmountKobo, &rule.PercentageBasisPoints); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read active split rules"})
			return
		}
		rules = append(rules, rule)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read active split rules"})
		return
	}

	result, err := split.Calculate(request.GrossAmountKobo, rules)
	if err != nil {
		if errors.Is(err, split.ErrFixedOverAllocation) || errors.Is(err, split.ErrPercentageOverAllocation) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not calculate split"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"preview": result})
}

func currentUserID(c *gin.Context) (string, bool) {
	value, ok := c.Get(auth.ContextUserID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return "", false
	}
	userID, ok := value.(string)
	if !ok || userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return "", false
	}
	return userID, true
}

