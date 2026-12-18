package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/e6qu/zzira/internal/cron"
	"html"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/zzira/internal/jql"
	"github.com/e6qu/zzira/internal/models"
	"github.com/jackc/pgx/v5"
)

var errSubscriptionScheduleExhausted = errors.New("that schedule never comes around")

// nextSubscriptionRun is when a filter, dashboard or report subscription next
// runs. The editors saved five-field daily and weekly schedules long before
// anyone could write their own, so those keep their meaning; anything else is
// a cron expression. Both are read in the subscription's own time zone.
func nextSubscriptionRun(expression, timezone string, after time.Time) (time.Time, error) {
	location := time.UTC
	if name := strings.TrimSpace(timezone); name != "" {
		loaded, err := time.LoadLocation(name)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: %q is not a time zone name such as Europe/Bucharest", ErrFilterValidation, name)
		}
		location = loaded
	}
	expression, err := subscriptionCronExpression(expression)
	if err != nil {
		return time.Time{}, err
	}
	schedule, parseErr := cron.Parse(expression)
	if parseErr != nil {
		return time.Time{}, fmt.Errorf("%w: %s", ErrFilterValidation, parseErr)
	}
	moment, ok := schedule.Next(after, location)
	if !ok {
		return time.Time{}, fmt.Errorf("%w: %w", ErrFilterValidation, errSubscriptionScheduleExhausted)
	}
	return moment.UTC(), nil
}

func subscriptionCronExpression(expression string) (string, error) {
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return expression, nil
	}
	if parts[2] != "*" || parts[3] != "*" || parts[0] != "0" || (parts[4] != "*" && len(parts[4]) != 1) {
		return "", fmt.Errorf("%w: a five-field schedule runs daily or weekly on the hour", ErrFilterValidation)
	}
	hour, err := strconv.Atoi(parts[1])
	if err != nil || hour < 0 || hour > 23 {
		return "", fmt.Errorf("%w: schedule hour must be between 0 and 23", ErrFilterValidation)
	}
	if parts[4] == "*" {
		return fmt.Sprintf("0 0 %d ? * *", hour), nil
	}
	weekday, err := strconv.Atoi(parts[4])
	if err != nil || weekday < 0 || weekday > 6 {
		return "", fmt.Errorf("%w: schedule weekday must be between 0 and 6", ErrFilterValidation)
	}
	return fmt.Sprintf("0 0 %d ? * %d", hour, weekday+1), nil
}

// A due occurrence still needs delivery when it is the last one. A NULL
// next_run_at stops scheduling while the final run remains claimable.
func subscriptionNextRunAfterDue(expression, timezone string, due time.Time) (*time.Time, error) {
	next, err := nextSubscriptionRun(expression, timezone, due)
	if errors.Is(err, errSubscriptionScheduleExhausted) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &next, nil
}

// FilterSubscriptionInput is one subscription as its owner describes it: when
// it runs, who it reaches, and whether an empty result is worth an email.
type FilterSubscriptionInput struct {
	Expression string
	Timezone   string
	Recipients []string
	// GroupID subscribes a group instead of a list of people, which needs the
	// Manage group filter subscriptions global permission.
	GroupID        string
	EmailWhenEmpty bool
}

func (s *Store) SaveFilterSubscription(ctx context.Context, workspaceID, userID, filterID string, input FilterSubscriptionInput) (*models.FilterSubscription, error) {
	expression, timezone, recipients := input.Expression, input.Timezone, input.Recipients
	// Anyone who can see a filter can subscribe to it, as Jira allows; the
	// read above is what decides whether they can see it.
	if _, err := s.FilterByID(ctx, workspaceID, userID, filterID); err != nil {
		return nil, err
	}
	groupID := strings.TrimSpace(input.GroupID)
	if groupID != "" {
		allowed, err := s.HasGlobalPermission(ctx, workspaceID, userID, "MANAGE_GROUP_FILTER_SUBSCRIPTIONS")
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, fmt.Errorf("%w: subscribing a group needs the Manage group filter subscriptions permission", ErrFilterPermission)
		}
		recipients = nil
	}
	next, err := nextSubscriptionRun(expression, timezone, time.Now())
	if err != nil {
		return nil, err
	}
	if len(recipients) > 50 {
		return nil, fmt.Errorf("%w: at most 50 recipients are supported", ErrFilterValidation)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(recipients))
	for _, id := range recipients {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var valid int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM memberships m JOIN users u ON u.id=m.user_id AND u.active WHERE m.workspace_id=$1 AND m.user_id=ANY($2::text[])`, workspaceID, clean).Scan(&valid); err != nil {
		return nil, err
	}
	if valid != len(clean) {
		return nil, fmt.Errorf("%w: every recipient must be an active workspace member", ErrFilterValidation)
	}
	if groupID != "" {
		var known bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM groups g JOIN directories d ON d.id=g.directory_id JOIN sites si ON si.organization_id=d.organization_id
			WHERE si.workspace_id=$1 AND g.id::text=$2)`, workspaceID, groupID).Scan(&known); err != nil {
			return nil, err
		}
		if !known {
			return nil, fmt.Errorf("%w: that group does not exist", ErrFilterValidation)
		}
	}
	encoded, _ := json.Marshal(clean)
	subscription := &models.FilterSubscription{
		FilterID: filterID, UserID: userID, CronExpression: expression, Timezone: timezone, Recipients: clean,
		GroupID: groupID, EmailWhenEmpty: input.EmailWhenEmpty, Enabled: true, NextRunAt: next.Format(time.RFC3339),
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO filter_subscriptions(filter_id,user_id,cron_expression,timezone,recipients,group_id,email_when_empty,enabled,next_run_at)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::uuid,$7,true,$8)
		ON CONFLICT(filter_id,user_id,cron_expression,COALESCE(group_id::text,'')) DO UPDATE SET timezone=EXCLUDED.timezone,recipients=EXCLUDED.recipients,email_when_empty=EXCLUDED.email_when_empty,enabled=true,next_run_at=EXCLUDED.next_run_at,last_error=''
		RETURNING id`, filterID, userID, expression, timezone, encoded, groupID, input.EmailWhenEmpty, next).Scan(&subscription.ID)
	if err != nil {
		return nil, err
	}
	if err = filterAudit(ctx, tx, workspaceID, userID, "filter.subscription-saved", filterID, expression); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return subscription, nil
}

func (s *Store) DeleteFilterSubscription(ctx context.Context, workspaceID, userID, filterID string, subscriptionID int64) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A subscription is its subscriber's to remove, whoever owns the filter:
	// fs.user_id already keeps one person out of another's schedule.
	result, err := tx.Exec(ctx, `DELETE FROM filter_subscriptions fs USING filters f WHERE fs.id=$1 AND fs.filter_id=$2 AND fs.user_id=$3 AND f.id=fs.filter_id AND f.workspace_id=$4`, subscriptionID, filterID, userID, workspaceID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrFilterPermission
	}
	if err = filterAudit(ctx, tx, workspaceID, userID, "filter.subscription-deleted", filterID, fmt.Sprint(subscriptionID)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) loadFilterSubscriptions(ctx context.Context, filters []*models.Filter, userID string) error {
	if len(filters) == 0 {
		return nil
	}
	ids, byID := make([]string, 0, len(filters)), map[string]*models.Filter{}
	for _, filter := range filters {
		ids, byID[filter.ID] = append(ids, filter.ID), filter
		filter.Subscriptions = []models.FilterSubscription{}
	}
	rows, err := s.Pool.Query(ctx, `SELECT fs.id,fs.filter_id,fs.user_id,fs.cron_expression,fs.timezone,fs.recipients,fs.enabled,COALESCE(to_char(fs.next_run_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),COALESCE(to_char(fs.last_run_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),fs.last_error,fs.last_result_count,COALESCE(fs.group_id::text,''),COALESCE(g.name,''),fs.email_when_empty
		FROM filter_subscriptions fs LEFT JOIN groups g ON g.id=fs.group_id
		WHERE fs.filter_id=ANY($1::text[]) AND fs.user_id=$2 ORDER BY fs.id`, ids, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var subscription models.FilterSubscription
		var raw []byte
		if err := rows.Scan(&subscription.ID, &subscription.FilterID, &subscription.UserID, &subscription.CronExpression, &subscription.Timezone, &raw, &subscription.Enabled, &subscription.NextRunAt, &subscription.LastRunAt, &subscription.LastError, &subscription.LastResultCount, &subscription.GroupID, &subscription.GroupName, &subscription.EmailWhenEmpty); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &subscription.Recipients); err != nil {
			return err
		}
		if filter := byID[subscription.FilterID]; filter != nil {
			filter.Subscriptions = append(filter.Subscriptions, subscription)
		}
	}
	return rows.Err()
}

// WorkspaceFilterSubscription is one person's filter email as an
// administrator sees it: whose it is, which filter, and how it is doing.
type WorkspaceFilterSubscription struct {
	ID                                             int64
	FilterID, FilterName, OwnerID, OwnerName       string
	CronExpression, Timezone, NextRunAt, LastError string
}

// WorkspaceFilterSubscriptions lists every filter email scheduled in the site,
// whoever owns it, so an administrator can see what the site sends.
func (s *Store) WorkspaceFilterSubscriptions(ctx context.Context, workspaceID string) ([]WorkspaceFilterSubscription, error) {
	rows, err := s.Pool.Query(ctx, `SELECT fs.id,fs.filter_id,f.name,fs.user_id,COALESCE(u.display_name,''),fs.cron_expression,fs.timezone,
		COALESCE(to_char(fs.next_run_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),fs.last_error
		FROM filter_subscriptions fs JOIN filters f ON f.id=fs.filter_id LEFT JOIN users u ON u.id=fs.user_id
		WHERE f.workspace_id=$1 ORDER BY f.name, u.display_name, fs.id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceFilterSubscription{}
	for rows.Next() {
		var item WorkspaceFilterSubscription
		if err := rows.Scan(&item.ID, &item.FilterID, &item.FilterName, &item.OwnerID, &item.OwnerName,
			&item.CronExpression, &item.Timezone, &item.NextRunAt, &item.LastError); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// DeleteWorkspaceFilterSubscription removes a filter email an administrator
// has decided the site should stop sending. It is scoped to the site rather
// than to the person who scheduled it, which is what separates it from the
// owner's own delete.
func (s *Store) DeleteWorkspaceFilterSubscription(ctx context.Context, workspaceID string, subscriptionID int64) error {
	result, err := s.Pool.Exec(ctx, `DELETE FROM filter_subscriptions fs USING filters f
		WHERE fs.id=$1 AND f.id=fs.filter_id AND f.workspace_id=$2`, subscriptionID, workspaceID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

type FilterSubscriptionRunner struct {
	Store   *Store
	BaseURL string
	Now     func() time.Time
}

type claimedFilterSubscription struct {
	RunID, SubscriptionID         int64
	Attempt                       int
	WorkspaceID, FilterID, UserID string
	Recipients                    []string
	// GroupID is the group this subscription emails, and EmailWhenEmpty
	// whether a filter that matches nothing is still worth sending.
	GroupID        string
	EmailWhenEmpty bool
	ScheduledFor   time.Time
}

func (r *FilterSubscriptionRunner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *FilterSubscriptionRunner) Run(ctx context.Context, workspaceID string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.DrainOnce(ctx, workspaceID); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("filter subscription runner: %v", err)
			}
		}
	}
}

func (r *FilterSubscriptionRunner) DrainOnce(ctx context.Context, workspaceID string) error {
	if r.Store == nil {
		return errors.New("filter subscription runner is not configured")
	}
	if err := r.enqueueDue(ctx, workspaceID); err != nil {
		return err
	}
	run, err := r.claim(ctx, workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	count, runErr := r.execute(ctx, run)
	return r.finish(ctx, run, count, runErr)
}

func (r *FilterSubscriptionRunner) enqueueDue(ctx context.Context, workspaceID string) error {
	tx, err := r.Store.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	var expression, timezone string
	var scheduled time.Time
	err = tx.QueryRow(ctx, `SELECT fs.id,fs.cron_expression,fs.timezone,fs.next_run_at FROM filter_subscriptions fs JOIN filters f ON f.id=fs.filter_id WHERE f.workspace_id=$1 AND fs.enabled AND fs.next_run_at<=$2 ORDER BY fs.next_run_at,fs.id FOR UPDATE OF fs SKIP LOCKED LIMIT 1`, workspaceID, r.now()).Scan(&id, &expression, &timezone, &scheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	next, err := subscriptionNextRunAfterDue(expression, timezone, scheduled)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO filter_subscription_runs(subscription_id,scheduled_for,available_at) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, id, scheduled, r.now()); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE filter_subscriptions SET next_run_at=$2 WHERE id=$1`, id, next); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// A worker that dies on the last attempt leaves no retries. The claim
// query records that timeout and returns only runs that can still be tried.
const subscriptionLeaseFailure = "Delivery did not finish before its final attempt expired."

// Holding the run row through the insert lets each recipient's email be
// queued only while this attempt still owns the run.
func (s *Store) queueSubscriptionEmail(ctx context.Context, runTable string, runID int64, attempt int, ws, email, subject, body, htmlBody, dedupe string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO email_outbox(workspace_id,recipient,subject,body,html_body,dedupe_key)
		SELECT $1,$2,$3,$4,$5,$6 FROM `+pgx.Identifier{runTable}.Sanitize()+`
		WHERE id=$7 AND state='RUNNING' AND attempts=$8 FOR SHARE
		ON CONFLICT(dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING`, ws, email, subject, body, htmlBody, dedupe, runID, attempt)
	return err
}

func (r *FilterSubscriptionRunner) claim(ctx context.Context, workspaceID string) (*claimedFilterSubscription, error) {
	run := &claimedFilterSubscription{}
	var raw []byte
	err := r.Store.Pool.QueryRow(ctx, `WITH candidate AS (
			SELECT fr.id,fr.attempts>=8 AS exhausted
			FROM filter_subscription_runs fr JOIN filter_subscriptions fs ON fs.id=fr.subscription_id JOIN filters f ON f.id=fs.filter_id
			WHERE f.workspace_id=$1 AND fs.enabled
			  AND ((fr.attempts<8 AND fr.state IN ('PENDING','FAILED') AND fr.available_at<=$2)
			    OR (fr.state='RUNNING' AND fr.claimed_at<$2-interval '5 minutes'))
			ORDER BY fr.scheduled_for,fr.id FOR UPDATE OF fr SKIP LOCKED LIMIT 1),
		claimed AS (UPDATE filter_subscription_runs fr SET
			state=CASE WHEN candidate.exhausted THEN 'FAILED' ELSE 'RUNNING' END,
			attempts=CASE WHEN candidate.exhausted THEN attempts ELSE attempts+1 END,
			claimed_at=CASE WHEN candidate.exhausted THEN claimed_at ELSE $2 END,
			completed_at=CASE WHEN candidate.exhausted THEN $2 END,
			result_count=CASE WHEN candidate.exhausted THEN 0 END,
			error=CASE WHEN candidate.exhausted THEN $3 ELSE '' END
			FROM candidate WHERE fr.id=candidate.id RETURNING fr.*),
		timed_out AS (UPDATE filter_subscriptions fs SET last_run_at=c.completed_at,last_result_count=c.result_count,last_error=c.error
			FROM claimed c WHERE fs.id=c.subscription_id AND c.state='FAILED')
		SELECT c.id,c.subscription_id,c.attempts,c.scheduled_for,f.workspace_id,f.id,fs.user_id,fs.recipients,COALESCE(fs.group_id::text,''),fs.email_when_empty
		FROM claimed c JOIN filter_subscriptions fs ON fs.id=c.subscription_id JOIN filters f ON f.id=fs.filter_id
		WHERE c.state='RUNNING'`, workspaceID, r.now(), subscriptionLeaseFailure).
		Scan(&run.RunID, &run.SubscriptionID, &run.Attempt, &run.ScheduledFor, &run.WorkspaceID, &run.FilterID, &run.UserID, &raw, &run.GroupID, &run.EmailWhenEmpty)
	if err == nil {
		err = json.Unmarshal(raw, &run.Recipients)
	}
	return run, err
}

// filterSubscriptionHTML is the HTML alternative to a filter email: the same
// work items, each one a link, in the style the notification mail already uses.
// Links are site-relative, so the mailer makes them absolute as it sends.
func filterSubscriptionHTML(filterName string, issues []*models.Issue, total int) string {
	escape := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="en"><body style="margin:0;padding:24px;background:#f7f8f9;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;color:#172b4d"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:600px;margin:0 auto;background:#ffffff;border:1px solid #dfe1e6;border-radius:8px"><tr><td style="padding:24px">`)
	b.WriteString(`<h1 style="margin:0 0 4px;font-size:20px;line-height:1.3">` + escape(filterName) + `</h1>`)
	fmt.Fprintf(&b, `<p style="margin:0 0 16px;font-size:14px;color:#626f86">%d work items match this filter.</p>`, total)
	if len(issues) == 0 {
		b.WriteString(`<p style="margin:0;font-size:14px">Nothing matches it at the moment.</p>`)
	}
	for _, issue := range issues {
		link := "/browse/" + url.PathEscape(issue.Key)
		b.WriteString(`<p style="margin:0 0 8px;font-size:14px"><a href="` + link + `" style="color:#0c66e4;font-weight:600;text-decoration:none">` + escape(issue.Key) + `</a> ` + escape(issue.Summary) + `</p>`)
	}
	if total > len(issues) {
		fmt.Fprintf(&b, `<p style="margin:16px 0 0;font-size:12px;color:#626f86">Showing the first %d results.</p>`, len(issues))
	}
	b.WriteString(`</td></tr></table><p style="max-width:600px;margin:16px auto 0;font-size:12px;color:#626f86">You receive this because you subscribed to this filter. <a href="/filters" style="color:#0c66e4">Manage your filter emails</a></p></body></html>`)
	return b.String()
}

func (r *FilterSubscriptionRunner) execute(ctx context.Context, run *claimedFilterSubscription) (int, error) {
	var filterName, expression string
	err := r.Store.Pool.QueryRow(ctx, `SELECT f.name,f.jql FROM filters f
		WHERE f.workspace_id=$1 AND f.id=$3 AND `+filterAccess+`
		AND EXISTS(SELECT 1 FROM memberships m JOIN users u ON u.id=m.user_id AND u.active
			WHERE m.workspace_id=f.workspace_id AND m.user_id=$2)`, run.WorkspaceID, run.UserID, run.FilterID).Scan(&filterName, &expression)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("the subscriber can no longer view this filter")
	}
	if err != nil {
		return 0, err
	}
	query, err := jql.Parse(expression)
	if err != nil {
		return 0, err
	}
	if err = r.Store.ExpandAppJQL(ctx, run.WorkspaceID, query); err != nil {
		return 0, err
	}
	resolver, err := r.Store.JQLResolver(ctx, run.WorkspaceID)
	if err != nil {
		return 0, err
	}
	recipients := run.Recipients
	if run.GroupID != "" {
		allowed, err := r.Store.HasGlobalPermission(ctx, run.WorkspaceID, run.UserID, "MANAGE_GROUP_FILTER_SUBSCRIPTIONS")
		if err != nil {
			return 0, err
		}
		if !allowed {
			return 0, errors.New("the subscriber can no longer subscribe groups")
		}
		// A group subscription reaches the group's active members, read when
		// the mail is sent rather than when it was scheduled.
		members, memberErr := r.Store.groupSubscriptionRecipients(ctx, run.WorkspaceID, run.GroupID)
		if memberErr != nil {
			return 0, memberErr
		}
		recipients = members
	} else if len(recipients) == 0 {
		recipients = []string{run.UserID}
	}
	search := func(account string) ([]*models.Issue, int, error) {
		compiled := jql.CompileAt(query, account, resolver, 2)
		if compiled.Err != nil {
			return nil, 0, compiled.Err
		}
		return r.Store.Search(ctx, run.WorkspaceID, account, compiled, 100, 0)
	}
	// The schedule's last result count is shown to the person who scheduled it.
	ownerIssues, ownerTotal, err := search(run.UserID)
	if err != nil {
		return 0, err
	}
	subject := strings.NewReplacer("\r", " ", "\n", " ").Replace("ZZIRA filter: " + filterName)
	baseURL := strings.TrimRight(r.BaseURL, "/")
	var failures []string
	for _, id := range recipients {
		email, name, active, err := r.Store.subscriptionRecipientEmail(ctx, run.WorkspaceID, id)
		if err != nil {
			return ownerTotal, err
		}
		if !active {
			failures = append(failures, name+" is no longer an active member of this site")
			continue
		}
		issues, total := ownerIssues, ownerTotal
		if id != run.UserID {
			issues, total, err = search(id)
			if err != nil {
				return ownerTotal, err
			}
		}
		if total == 0 && !run.EmailWhenEmpty {
			continue
		}
		lines := []string{fmt.Sprintf("%d work items match %s.", total, filterName), ""}
		for _, issue := range issues {
			lines = append(lines, issue.Key+"  "+issue.Summary+"  "+baseURL+"/browse/"+issue.Key)
		}
		if total > len(issues) {
			lines = append(lines, "", fmt.Sprintf("Showing the first %d results.", len(issues)))
		}
		dedupe := fmt.Sprintf("filter-subscription:%d:%s", run.RunID, id)
		if err = r.Store.queueSubscriptionEmail(ctx, "filter_subscription_runs", run.RunID, run.Attempt, run.WorkspaceID, email, subject, strings.Join(lines, "\n"), filterSubscriptionHTML(filterName, issues, total), dedupe); err != nil {
			return ownerTotal, err
		}
	}
	if len(failures) > 0 {
		return ownerTotal, errors.New(strings.Join(failures, "; "))
	}
	return ownerTotal, nil
}

func (r *FilterSubscriptionRunner) finish(ctx context.Context, run *claimedFilterSubscription, count int, runErr error) error {
	message, state := "", "SUCCEEDED"
	if runErr != nil {
		message, state = runErr.Error(), "FAILED"
		if len(message) > 2000 {
			message = message[:2000]
		}
	}
	_, err := r.Store.Pool.Exec(ctx, `WITH finished AS (UPDATE filter_subscription_runs SET state=$2,completed_at=$3::timestamptz,result_count=$4,error=$5,available_at=CASE WHEN $2='FAILED' THEN $3::timestamptz+make_interval(secs=>LEAST(3600,power(2,attempts)::int*5)) ELSE available_at END WHERE id=$1 AND state='RUNNING' AND attempts=$6 RETURNING subscription_id) UPDATE filter_subscriptions fs SET last_run_at=$3::timestamptz,last_result_count=$4,last_error=$5 FROM finished WHERE fs.id=finished.subscription_id`, run.RunID, state, r.now(), count, message, run.Attempt)
	return err
}

// groupSubscriptionRecipients lists the active workspace members of a group a
// filter subscription emails.
func (s *Store) groupSubscriptionRecipients(ctx context.Context, workspaceID, groupID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT u.id FROM group_members gm
		JOIN users u ON u.id=gm.user_id AND u.active
		JOIN memberships m ON m.user_id=u.id AND m.workspace_id=$1
		WHERE gm.group_id::text=$2 ORDER BY u.id`, workspaceID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		members = append(members, id)
	}
	return members, rows.Err()
}
