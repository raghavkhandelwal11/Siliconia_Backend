package privacy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ids"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/messaging"
)

// GrievanceDue is how long Siliconics has to answer a grievance. The DPDP
// Rules 2025 allow at most 90 days; Siliconics promises 30.
const GrievanceDue = 30 * 24 * time.Hour

// Grievance is a complaint about how personal data is handled.
type Grievance struct {
	ID             uuid.UUID  `json:"id"`
	Number         string     `json:"number"`
	AccountID      *uuid.UUID `json:"accountId,omitempty"`
	Contact        string     `json:"contact"`
	Subject        string     `json:"subject"`
	Body           string     `json:"body"`
	Status         string     `json:"status"`
	Resolution     *string    `json:"resolution,omitempty"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	AcknowledgedAt time.Time  `json:"acknowledgedAt"`
	DueAt          time.Time  `json:"dueAt"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

var ErrGrievance = httpx.NewError(http.StatusBadRequest, "VALIDATION_FAILED",
	"Give a subject (3 to 120 characters) and describe the problem (10 to 4,000 characters)")

const grievanceCols = `id, number, account_id, contact, subject, body, status, resolution, resolved_at, acknowledged_at, due_at, created_at, updated_at`

func scanGrievance(row pgx.Row) (Grievance, error) {
	var g Grievance
	err := row.Scan(&g.ID, &g.Number, &g.AccountID, &g.Contact, &g.Subject, &g.Body, &g.Status, &g.Resolution,
		&g.ResolvedAt, &g.AcknowledgedAt, &g.DueAt, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, httpx.ErrNotFound
	}
	return g, err
}

func grievanceNumber() string {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[n.Int64()]
	}
	return "GR-" + string(b)
}

// RaiseGrievance records a grievance from a signed-in person and sends the
// acknowledgement with its number and answer-by date.
func (s *Service) RaiseGrievance(ctx context.Context, accountID uuid.UUID, subject, body string) (Grievance, error) {
	subject, body = strings.TrimSpace(subject), strings.TrimSpace(body)
	if n := len([]rune(subject)); n < 3 || n > 120 {
		return Grievance{}, ErrGrievance
	}
	if n := len([]rune(body)); n < 10 || n > 4000 {
		return Grievance{}, ErrGrievance
	}
	if s.Limiter != nil {
		if res, err := s.Limiter.Allow(ctx, "grievance", accountID.String(), 5, 24*time.Hour); err == nil && !res.Allowed {
			return Grievance{}, httpx.ErrRateLimited.WithDetail("You can raise 5 grievances a day")
		}
	}
	var phone, email *string
	if err := s.Pool.QueryRow(ctx, `SELECT phone_e164, email FROM accounts WHERE id = $1`, accountID).Scan(&phone, &email); err != nil {
		return Grievance{}, err
	}
	contact := "account"
	switch {
	case phone != nil:
		contact = *phone
	case email != nil:
		contact = *email
	}
	id := ids.New()
	now := s.now()
	g, err := scanGrievance(s.Pool.QueryRow(ctx, `INSERT INTO grievances (id, number, account_id, contact, subject, body, acknowledged_at, due_at, created_at, updated_at)
	    VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $7, $7) RETURNING `+grievanceCols,
		id, grievanceNumber(), accountID, contact, subject, body, now, now.Add(GrievanceDue)))
	if err != nil {
		return Grievance{}, err
	}
	if phone != nil && s.Messages != nil {
		ist := time.FixedZone("IST", 19800)
		// The grievance is recorded and shown on screen; the text is a courtesy.
		_, _ = s.Messages.Send(ctx, messaging.Message{
			Channel: messaging.SMS, To: *phone, Template: "grievance_ack",
			Body: fmt.Sprintf("Siliconics received your grievance %s. We will answer by %s.", g.Number, g.DueAt.In(ist).Format("2 Jan 2006")),
		})
	}
	return g, nil
}

// MyGrievances lists a person's grievances, newest first.
func (s *Service) MyGrievances(ctx context.Context, accountID uuid.UUID) ([]Grievance, error) {
	return s.listGrievances(ctx, `SELECT `+grievanceCols+` FROM grievances WHERE account_id = $1 ORDER BY created_at DESC LIMIT 100`, accountID)
}

// OpenGrievances lists unresolved grievances, the soonest due first (admin).
func (s *Service) OpenGrievances(ctx context.Context, all bool) ([]Grievance, error) {
	where := "WHERE status <> 'RESOLVED'"
	if all {
		where = ""
	}
	return s.listGrievances(ctx, `SELECT `+grievanceCols+` FROM grievances `+where+` ORDER BY (status = 'RESOLVED'), due_at LIMIT 500`)
}

func (s *Service) listGrievances(ctx context.Context, q string, args ...any) ([]Grievance, error) {
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grievance{}
	for rows.Next() {
		g, err := scanGrievance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AnswerGrievance moves a grievance on (admin): IN_PROGRESS, or RESOLVED with
// the answer, which is texted to the person.
func (s *Service) AnswerGrievance(ctx context.Context, adminID, id uuid.UUID, status, resolution string) (Grievance, error) {
	resolution = strings.TrimSpace(resolution)
	switch {
	case status == "IN_PROGRESS":
	case status == "RESOLVED" && len([]rune(resolution)) >= 10 && len([]rune(resolution)) <= 4000:
	default:
		return Grievance{}, httpx.NewError(http.StatusBadRequest, "VALIDATION_FAILED",
			"Set status IN_PROGRESS, or RESOLVED with the answer (10 to 4,000 characters)")
	}
	var res *string
	if status == "RESOLVED" {
		res = &resolution
	}
	g, err := scanGrievance(s.Pool.QueryRow(ctx, `UPDATE grievances SET status = $2::text, resolution = coalesce($3::text, resolution),
	    resolved_by = CASE WHEN $2::text = 'RESOLVED' THEN $4::uuid ELSE NULL END,
	    resolved_at = CASE WHEN $2::text = 'RESOLVED' THEN now() ELSE NULL END, updated_at = now()
	    WHERE id = $1 AND status <> 'RESOLVED' RETURNING `+grievanceCols, id, status, res, adminID))
	if err != nil {
		return Grievance{}, err
	}
	auditID, _ := uuid.NewV7()
	_, _ = s.Pool.Exec(ctx, `INSERT INTO audit_log (id, actor_id, action, target_type, target_id, after)
	    VALUES ($1, $2, 'grievance.'||lower($3::text), 'grievance', $4, jsonb_build_object('status', $3::text))`, auditID, adminID, status, g.Number)
	if status == "RESOLVED" && strings.HasPrefix(g.Contact, "+91") && s.Messages != nil {
		_, _ = s.Messages.Send(ctx, messaging.Message{
			Channel: messaging.SMS, To: g.Contact, Template: "grievance_resolved",
			Body: fmt.Sprintf("Siliconics answered your grievance %s. See it under Account, Privacy.", g.Number),
		})
	}
	return g, nil
}
