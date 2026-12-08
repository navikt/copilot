package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var notifyFailures = promauto.NewCounter(prometheus.CounterOpts{
	Name: "fleet_control_notify_failures_total",
	Help: "Slack notices that could not be sent.",
})

// slackNotifier posts one line to team copilot's channel when an MCPServer is
// published, revoked or rolled back (ROS FG-14). A nil notifier does nothing.
type slackNotifier struct {
	url    string
	client *http.Client
	// done, when set, is called after each send; tests wait on it.
	done func()
}

func newSlackNotifier(url string) *slackNotifier {
	if url = strings.TrimSpace(url); url == "" {
		slog.Info("FLEET_SLACK_WEBHOOK_URL not set; Slack notices are off")
		return nil
	}
	return &slackNotifier{url: url, client: &http.Client{Timeout: 5 * time.Second}}
}

var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "*", "∗", "_", "＿", "~", "∼", "`", "'")

// serverNotice is the Slack line. by is "owner" or "platform". It holds no
// NAVident and no upstream URL: both are user data.
func serverNotice(action, ns, name string, gen int, by string, changed ...string) string {
	verb := map[string]string{"approve": "publisert", "auto": "publisert uten godkjenning", "revoke": "trukket tilbake", "rollback": "rullet tilbake"}[action]
	who := "eierteamet"
	if by == "platform" {
		who = "plattformteamet"
	}
	text := fmt.Sprintf("MCPServer %s: %s/%s, generasjon %d, team %s (utført av %s)",
		verb, slackEscaper.Replace(ns), slackEscaper.Replace(name), gen, slackEscaper.Replace(ns), who)
	if len(changed) > 0 {
		text += ", endret: " + slackEscaper.Replace(strings.Join(changed, ", "))
	}
	return text
}

// notify sends text in the background. Call it only after the commit; a
// failure is logged and counted, never returned.
func (n *slackNotifier) notify(text string) {
	if n == nil {
		return
	}
	go func() {
		if n.done != nil {
			defer n.done()
		}
		if err := n.send(text); err != nil {
			notifyFailures.Inc()
			slog.Warn("slack notice failed", "error", err)
		}
	}()
}

func (n *slackNotifier) send(text string) error {
	body, _ := json.Marshal(map[string]string{
		"channel": cmp.Or(strings.TrimSpace(os.Getenv("SLACK_CHANNEL")), "#github-copilot-alerts"),
		"text":    text,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Slack webhook URL") // err holds the URL, a secret
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req) //nolint:gosec // URL is the operator-set webhook secret, not user input
	if err != nil {
		var transport *url.Error
		if errors.As(err, &transport) {
			return transport.Err // *url.Error's message holds the webhook URL, a secret
		}
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("slack answered %d", resp.StatusCode)
	}
	return nil
}

// notifyServer reads the committed generation and sends the notice.
func (s *server) notifyServer(ctx context.Context, db *DB, action, ns, name, by string, changed ...string) {
	if s.notifier == nil || isDryRun(ctx) {
		return
	}
	obj, err := db.serverObject(ctx, ns, name)
	if err != nil {
		notifyFailures.Inc()
		slog.Warn("slack notice: read server", "error", err)
		return
	}
	s.notifier.notify(serverNotice(action, ns, name, obj.Status.PublishedGeneration, by, changed...))
}

// queueNotice writes the team's notice in tx, so it commits with the change
// or not at all (F180). The sender delivers it later; the change never waits.
func queueNotice(ctx context.Context, tx pgx.Tx, kind, ns, name string, gen int, change, role string) error {
	return queueNoticeTo(ctx, tx, ns, "", kind, ns, name, gen, change, role)
}

// queueNoticeTo is queueNotice for a given team, with the MCP server of a revoked grant ("" for none).
func queueNoticeTo(ctx context.Context, tx pgx.Tx, team, server, kind, ns, name string, gen int, change, role string) error {
	_, err := tx.Exec(ctx, `INSERT INTO notice_outbox (team, server, kind, namespace, name, generation, change, role) VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8)`,
		team, server, kind, ns, name, gen, change, role)
	return err
}

// teamNotice is the Slack line for an outbox row: team, resource and kind of
// change only, never a person (F181, privacy). The name is in /fleet.
func teamNotice(team, server, kind, ns, name string, gen int, change, role string) string {
	verb := map[string]string{"created": "opprettet", "published": "publisert", "widened": "utvidet", "revoked": "trukket tilbake",
		"access-revoked": "fikk tilgangen til en MCP-server trukket tilbake"}[change]
	who := map[string]string{"team-self": "av teamet", "operator": "av team copilot", "grant": "etter tilgang fra eierteamet til MCP-serveren",
		"owner": "av eierteamet til MCP-serveren"}[role]
	line := fmt.Sprintf("%s %s %s: %s/%s, generasjon %d, team %s",
		kind, verb, who, slackEscaper.Replace(ns), noticeName(name), gen, slackEscaper.Replace(team))
	if sns, sname, ok := strings.Cut(server, "/"); ok {
		line += fmt.Sprintf(", MCP-server %s/%s", slackEscaper.Replace(sns), noticeName(sname))
	}
	return line
}

// noticeName hides a resource name that holds a NAVident or an oid (#3816): the
// Slack line never names a person. The name is in /fleet behind login.
func noticeName(name string) string {
	if identInText.MatchString(name) {
		return "(navn skjult)"
	}
	return slackEscaper.Replace(name)
}

const noticeAttemptsBeforeAlert = 5

// deliverNotices sends due outbox rows one at a time, each in its own
// transaction so a slow Slack holds one row lock. It returns how many it sent.
func deliverNotices(ctx context.Context, db *DB, n *slackNotifier) (int, error) {
	sent := 0
	for {
		done := false
		err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			var id int64
			var team, server, kind, ns, name, change, role string
			var gen, attempts int
			err := tx.QueryRow(ctx, `SELECT id, COALESCE(team, namespace), COALESCE(server, ''), kind, namespace, name, generation, change, role, attempts FROM notice_outbox
				WHERE delivered_at IS NULL AND next_attempt_at <= clock_timestamp() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).
				Scan(&id, &team, &server, &kind, &ns, &name, &gen, &change, &role, &attempts)
			if errors.Is(err, pgx.ErrNoRows) {
				done = true
				return nil
			}
			if err != nil {
				return err
			}
			if sendErr := n.send(teamNotice(team, server, kind, ns, name, gen, change, role)); sendErr != nil {
				notifyFailures.Inc()
				attempts++
				if attempts == noticeAttemptsBeforeAlert {
					slog.Error("team notice still not delivered", "kind", kind, "namespace", ns, "name", name, "attempts", attempts, "error", sendErr)
				}
				_, err = tx.Exec(ctx, `UPDATE notice_outbox SET attempts = $2, next_attempt_at = clock_timestamp() + least(interval '1 hour', interval '30 seconds' * power(2, least($2 - 1, 7)))
					WHERE id = $1`, id, attempts)
				done = true // retry later, not in this pass
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE notice_outbox SET delivered_at = clock_timestamp(), attempts = attempts + 1 WHERE id = $1`, id); err != nil {
				return err
			}
			sent++
			return auditV1(ctx, tx, caller{Ident: "fleet-control", Kind: "System"}, "notice_delivered", kind, ns, name, &gen, map[string]any{"change": change, "role": role, "team": team})
		})
		if err != nil || done {
			return sent, err
		}
	}
}

// noticeLoop delivers the outbox until ctx ends. Without a webhook it never
// starts: the rows stay, and the history in /fleet is the team's only notice.
func noticeLoop(ctx context.Context, db *DB, n *slackNotifier, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := deliverNotices(ctx, db, n); err != nil && ctx.Err() == nil {
			slog.Warn("team notices", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// revokeRole is the outbox role of a revocation by "owner" or "platform".
func revokeRole(by string) string {
	if by == "platform" {
		return "operator"
	}
	return "team-self"
}
