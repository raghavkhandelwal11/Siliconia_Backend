package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/messaging"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// alert emails a person when an incident opens and when it is over. The
// delivery is recorded per event, so a retry never sends it twice.
func (s *Service) alert(ctx context.Context, topic, eventID string, payload []byte) error {
	if s.Alerts == nil || s.AlertTo == "" || !strings.HasPrefix(topic, "health.incident_") {
		return nil
	}
	var p struct{ Check, Error string }
	if json.Unmarshal(payload, &p) != nil || p.Check == "" {
		return nil
	}
	m := messaging.Message{Channel: messaging.Email, To: s.AlertTo, Template: "health_alert",
		Subject: "[Siliconics] Problem: " + p.Check,
		Body: fmt.Sprintf("The check \"%s\" is failing on %s.\n\nLast error: %s\n\nDetails: %s/admin/health\nYou get one more email when it recovers.",
			p.Check, s.PublicURL, p.Error, strings.TrimRight(s.PublicURL, "/"))}
	if topic == "health.incident_resolved" {
		m.Subject = "[Siliconics] Recovered: " + p.Check
		m.Body = fmt.Sprintf("The check \"%s\" is passing again on %s.", p.Check, s.PublicURL)
	}
	first, err := s.Q.ClaimAlert(ctx, store.ClaimAlertParams{Provider: "alert-email", EventID: eventID})
	if err != nil || first == 0 {
		return err
	}
	if _, err := s.Alerts.Send(ctx, m); err != nil {
		if rerr := s.Q.ReleaseAlert(ctx, store.ReleaseAlertParams{Provider: "alert-email", EventID: eventID}); rerr != nil {
			s.Log.Warn("alert email release", "err", rerr)
		}
		return fmt.Errorf("alert email: %w", err) // the queue tries again
	}
	return nil
}
