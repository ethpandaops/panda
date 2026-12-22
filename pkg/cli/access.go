package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ethpandaops/panda/pkg/access"
	"github.com/ethpandaops/panda/pkg/auth/client"
)

const (
	accessCommandName = "access"

	approvalsTimeout = 30 * time.Second
	grantPending     = "pending"
	grantApproved    = "approved"
)

var (
	accessURL           string
	accessAcceptChanges bool

	accessRequestFor            time.Duration
	accessRequestFutureSessions bool
	accessRequestWait           bool
	accessRequestTimeout        time.Duration

	accessRevokeReason    string
	accessRevokeNoBrowser bool

	accessPollInterval = 3 * time.Second
)

var accessCmd = &cobra.Command{
	GroupID: groupSetup,
	Use:     accessCommandName,
	Short:   "Ask for time-limited access and manage it",
	Hidden:  true,
	Long: `Ask for access you don't have, for a limited time, and see or end what you were
given. A person approves each request in a browser.

panda talks to the approvals service in your access list, with a token it
exchanges for approvals.audience the way 'panda kube setup' does. It pins the
service the first time it uses it, and refuses a served list that changes the
service until you pass --accept-changes.`,
}

var accessRequestCmd = &cobra.Command{
	Use:   "request ACTION RESOURCE",
	Short: "Ask for access and print the link that approves it",
	Long: `Ask for one action on one resource, for as long as --for says. The service's
policy decides what can be asked for and who may approve it.

panda prints the approval link and the request's ID on stdout, one per line, and
everything else on stderr. With --wait it then waits for the approval: it exits 0
once the request is approved, and 1 when it's deleted, expires or --timeout
passes.`,
	Example: `  panda access request k8s:exec prod-eu/shop/pods/web-0 --for 30m
  panda access request ssh:login prod-eu/hosts/web-1 --wait --timeout 10m`,
	Args: cobra.ExactArgs(2),
	RunE: runAccessRequest,
}

var accessListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the requests and grants you may manage",
	Args:  cobra.NoArgs,
	RunE:  runAccessList,
}

var accessDeleteCmd = &cobra.Command{
	Use:   "delete ID",
	Short: "Delete a request or end a grant",
	Args:  cobra.ExactArgs(1),
	RunE:  runAccessDelete,
}

var accessRevokeCmd = &cobra.Command{
	Use:   "revoke PERSON",
	Short: "Open the page that revokes all of a person's access",
	Long: `Print the page that revokes a person's access, and their agents', and open it in
your browser. Nothing is revoked until an admin confirms there.`,
	Args: cobra.ExactArgs(1),
	RunE: runAccessRevoke,
}

func init() {
	rootCmd.AddCommand(accessCmd)
	accessCmd.AddCommand(accessRequestCmd, accessListCmd, accessDeleteCmd, accessRevokeCmd)

	accessCmd.PersistentFlags().StringVar(&accessURL, "url", "", "approvals service to use, when the access list has several")
	accessCmd.PersistentFlags().BoolVar(&accessAcceptChanges, acceptChangesFlag, false, "accept a served approvals service that differs from the one panda pinned")

	accessRequestCmd.Flags().DurationVar(&accessRequestFor, "for", time.Hour, "how long the access lasts, from now")
	accessRequestCmd.Flags().BoolVar(&accessRequestFutureSessions, "future-sessions", false, "cover all your agent sessions, including ones that start later; only a person can ask for this")
	accessRequestCmd.Flags().BoolVar(&accessRequestWait, "wait", false, "wait until it's approved")
	accessRequestCmd.Flags().DurationVar(&accessRequestTimeout, "timeout", 15*time.Minute, "how long --wait waits")

	accessRevokeCmd.Flags().StringVar(&accessRevokeReason, "reason", "", "why, kept with the revocation")
	accessRevokeCmd.Flags().BoolVar(&accessRevokeNoBrowser, "no-browser", false, "print the page without opening a browser")
}

type accessGrant struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Approver string `json:"approver,omitempty"`
	Approve  string `json:"approve,omitempty"`
	Grant    struct {
		Subject   string `json:"subject"`
		Requester string `json:"requester"`
		Owner     string `json:"owner"`
		Action    string `json:"action"`
		Resource  string `json:"resource"`
		ExpiresAt int64  `json:"expires_at"`
	} `json:"grant"`
}

func runAccessRequest(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	if accessRequestFor < time.Second {
		return errors.New("--for must be at least a second")
	}

	service, err := resolveApprovals(ctx, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	var created accessGrant

	err = service.call(ctx, http.MethodPost, "/requests", map[string]any{
		"action":          args[0],
		"resource":        args[1],
		"expires_in":      int64(accessRequestFor / time.Second),
		"future_sessions": accessRequestFutureSessions,
	}, &created)
	if err != nil {
		return err
	}

	if created.ID == "" || !strings.HasPrefix(created.Approve, service.url+"/") {
		return fmt.Errorf("the approvals service at %s answered without an approval link of its own", service.url)
	}

	if isJSON() && !accessRequestWait {
		return printJSON(created)
	}

	stderr := cmd.ErrOrStderr()
	link := cmd.OutOrStdout()

	if isJSON() {
		link = stderr
	}

	_, _ = fmt.Fprintf(link, "%s\n%s\n", printable(created.Approve), printable(created.ID))
	_, _ = fmt.Fprintf(stderr, "Someone who may approve it has to open that link. If approved, it lasts until %s.\n", grantTime(created.Grant.ExpiresAt))

	if !accessRequestWait {
		return nil
	}

	approved, err := service.wait(ctx, created.ID, accessRequestTimeout)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprintf(stderr, "Approved by %s.\n", printable(approved.Approver))

	if isJSON() {
		return printJSON(approved)
	}

	return nil
}

func runAccessList(cmd *cobra.Command, _ []string) error {
	ctx := commandContext(cmd)

	service, err := resolveApprovals(ctx, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	var listed struct {
		Grants []accessGrant `json:"grants"`
	}

	if err := service.call(ctx, http.MethodGet, "/grants", nil, &listed); err != nil {
		return err
	}

	if isJSON() {
		return printJSON(listed)
	}

	if len(listed.Grants) == 0 {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No requests or grants.")

		return nil
	}

	rows := make([][]string, 0, len(listed.Grants))
	for _, g := range listed.Grants {
		row := []string{g.ID, g.Status, grantTime(g.Grant.ExpiresAt), g.Grant.Subject, g.Grant.Action, g.Grant.Resource, orNone(g.Approver)}
		for i := range row {
			row[i] = printable(row[i])
		}

		rows = append(rows, row)
	}

	printTable([]string{"ID", "STATUS", "UNTIL", "WHO", "ACTION", "RESOURCE", "APPROVED BY"}, rows)

	return nil
}

func runAccessDelete(cmd *cobra.Command, args []string) error {
	ctx := commandContext(cmd)

	service, err := resolveApprovals(ctx, cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	if err := service.call(ctx, http.MethodDelete, "/grants/"+url.PathEscape(args[0]), nil, nil); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Deleted %s.\n", printable(args[0]))

	return nil
}

func runAccessRevoke(cmd *cobra.Command, args []string) error {
	service, err := resolveApprovals(commandContext(cmd), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	page := service.url + "/revoke/" + url.PathEscape(args[0])
	if accessRevokeReason != "" {
		page += "?" + url.Values{"reason": {accessRevokeReason}}.Encode()
	}

	if isJSON() {
		if err := printJSON(map[string]string{"revoke": page}); err != nil {
			return err
		}
	} else {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), page)
	}

	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Nothing is revoked until an admin confirms on that page.\n")

	if !accessRevokeNoBrowser {
		openSignInURL(cmd.ErrOrStderr(), page)
	}

	return nil
}

type approvalsService struct {
	url      string
	audience string
	session  *session
	tokens   *client.Tokens
}

func (s *approvalsService) token(ctx context.Context) (string, error) {
	if s.tokens == nil || time.Until(s.tokens.ExpiresAt) < time.Minute {
		tokens, err := s.session.Exchange(ctx, s.audience)
		if err != nil {
			return "", fmt.Errorf("getting a token for the approvals service: %w", err)
		}

		s.tokens = tokens
	}

	return s.tokens.AccessToken, nil
}

func resolveApprovals(ctx context.Context, stderr io.Writer) (*approvalsService, error) {
	entries, local, err := loadAccessList(ctx, stderr)
	if err != nil {
		return nil, err
	}

	entry, err := approvalsEntry(entries, accessURL)
	if err != nil {
		return nil, err
	}

	if err := pinApprovals([]access.Entry{entry}, localDestinationsOf(local), accessAcceptChanges, "panda access list --"+acceptChangesFlag); err != nil {
		return nil, err
	}

	envCommand := os.Getenv(subjectTokenCommandEnv)
	if envCommand != "" && !entry.Local {
		return nil, fmt.Errorf("$%s only runs for issuers in your access config: add issuer %s with client %s to the access section of config.user.yaml to use %s",
			subjectTokenCommandEnv, entry.IssuerURL, entry.ClientID, entry.Approvals.URL)
	}

	return &approvalsService{
		url:      trimURL(entry.Approvals.URL),
		audience: entry.Approvals.Audience,
		session:  entrySession(entry, envCommand, stderr, true),
	}, nil
}

func approvalsEntry(entries []access.Entry, wanted string) (access.Entry, error) {
	var urls []string

	found := access.Entry{}

	for _, entry := range entries {
		if entry.Approvals == nil {
			continue
		}

		service := trimURL(entry.Approvals.URL)
		if wanted == "" || trimURL(wanted) == service {
			found = entry
		}

		urls = append(urls, service)
	}

	slices.Sort(urls)

	switch {
	case len(urls) == 0:
		return found, errors.New("no access entry has an approvals service: sign in with 'panda auth login' so the proxy can list it, " +
			"or add an approvals block to the access section of config.user.yaml")
	case found.Approvals == nil:
		return found, fmt.Errorf("no access entry has the approvals service %s; it lists: %s", wanted, strings.Join(urls, ", "))
	case wanted == "" && len(urls) > 1:
		return found, fmt.Errorf("the access list has several approvals services; pick one with --url: %s", strings.Join(urls, ", "))
	}

	return found, nil
}

func (s *approvalsService) wait(ctx context.Context, id string, timeout time.Duration) (accessGrant, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("%s wasn't approved within %s; the link still works until the request lapses", id, timeout))
	defer cancel()

	for {
		var current accessGrant

		err := s.call(ctx, http.MethodGet, "/requests/"+url.PathEscape(id), nil, &current)

		var refused *approvalsError

		switch {
		case errors.As(err, &refused) && refused.status == http.StatusNotFound:
			return current, fmt.Errorf("%s was deleted or expired before anyone approved it", id)
		case errors.As(err, &refused) && refused.status < http.StatusInternalServerError:
			return current, err
		case err == nil && current.Status == grantApproved:
			return current, nil
		case err == nil && current.Status != grantPending:
			return current, fmt.Errorf("%s is %q", id, printable(current.Status))
		}

		select {
		case <-ctx.Done():
			return current, context.Cause(ctx)
		case <-time.After(accessPollInterval):
		}
	}
}

type approvalsError struct {
	status  int
	message string
}

func (e *approvalsError) Error() string { return e.message }

var approvalsClient = &http.Client{
	Timeout:       approvalsTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *approvalsService) call(ctx context.Context, method, path string, body, into any) error {
	token, err := s.token(ctx)
	if err != nil {
		return err
	}

	var payload io.Reader = http.NoBody

	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}

		payload = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, s.url+path, payload)
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := approvalsClient.Do(req)
	if err != nil {
		return fmt.Errorf("asking the approvals service at %s: %w", s.url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("reading the approvals service's answer: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &approvalsError{status: resp.StatusCode, message: fmt.Sprintf("the approvals service at %s answered %d: %s", s.url, resp.StatusCode, approvalsMessage(data))}
	}

	if into == nil {
		return nil
	}

	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("reading the approvals service's answer: %w", err)
	}

	return nil
}

func approvalsMessage(body []byte) string {
	var parsed struct {
		Error    string   `json:"error"`
		Problems []string `json:"problems"`
	}

	if json.Unmarshal(body, &parsed) != nil || parsed.Error == "" {
		return "no reason given"
	}

	if len(parsed.Problems) > 0 {
		return printable(parsed.Error + ": " + strings.Join(parsed.Problems, "; "))
	}

	return printable(parsed.Error)
}

func grantTime(unix int64) string {
	return time.Unix(unix, 0).Local().Format("2006-01-02 15:04 MST")
}
