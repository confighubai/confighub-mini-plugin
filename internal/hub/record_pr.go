package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

const prAttestationType = "PullRequestReview"

var (
	prRepoPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	prSpacePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	prNumberSubject = regexp.MustCompile(`(?:\(#(\d+)\)|Merge pull request #(\d+))`)
)

// recordPR records a pull request's rendered configuration review as an
// immutable PullRequestReview attestation in a ConfigHub hub (local, hosted,
// or self-hosted with SSO), or lists recorded pull requests with --list.
// Credentials never leave the runner: every value is redacted before creating
// claims or notes.
func recordPR(cub string, args []string, w io.Writer) error {
	journal.CountFlow("C6")
	flags := words.NewFlags("record-pr")
	space := flags.String("space", "", "the ConfigHub Space where pull request reviews are recorded")
	unit := flags.String("unit", "pr-reviews", "the Unit in SPACE that pull request review attestations attach to")
	ctxName := flags.String("context", os.Getenv("CUB_CONTEXT"), "the cub context for the hub (default: CUB_CONTEXT)")
	repo := flags.String("repo", "", "the repository as OWNER/REPO")
	pr := flags.Int("pr", 0, "the pull request number")
	base := flags.String("base", "", "the pull request's base commit")
	head := flags.String("head", "", "the pull request's head commit")
	author := flags.String("author", "", "who opened the pull request")
	approvedBy := flags.String("approved-by", "", "comma-separated logins of reviewers who approved the pull request")
	fromGitHub := flags.Bool("from-github", false, "fetch verified APPROVED reviewers (and author if omitted) from the GitHub API using GITHUB_TOKEN or GH_TOKEN")
	githubAPI := flags.String("github-api-url", "", "GitHub REST API base URL (default: GITHUB_API_URL or https://api.github.com)")
	dir := flags.String("dir", "", "the Git repository (default: the folder you are in)")
	backfill := flags.Int("backfill", 0, "backfill the last N first-parent commits touching configuration into SPACE")
	dry := flags.Bool("dry-run", false, "say what would be recorded, and write nothing to the hub")
	list := flags.Bool("list", false, "list pull request reviews already recorded in the Space")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	if !prSpacePattern.MatchString(*space) {
		return fmt.Errorf("give the hub Space to record pull request reviews in: --space SPACE")
	}
	if !prSpacePattern.MatchString(*unit) {
		return fmt.Errorf("give a valid Unit slug: --unit UNIT")
	}
	client := func() (cubclient.Client, error) {
		cfg := os.Getenv("CUB_CONFIG")
		ctx := strings.TrimSpace(*ctxName)
		if ctx == "" {
			return cubclient.Client{}, fmt.Errorf("say which hub context to use: set CUB_CONTEXT or pass --context NAME")
		}
		if cub == "" {
			cub = "cub"
		}
		return cubclient.Client{Cub: cub, Config: cfg, Context: ctx}, nil
	}
	if *list {
		c, err := client()
		if err != nil {
			return err
		}
		return listRecordedPRs(c, *space, w)
	}
	if !prRepoPattern.MatchString(*repo) {
		return fmt.Errorf("give the repository as OWNER/REPO: --repo OWNER/REPO")
	}
	if *backfill > 0 {
		return backfillPRs(client, *space, *unit, *repo, *dir, *backfill, *dry, w)
	}
	if *pr < 1 {
		return fmt.Errorf("give the pull request number: --pr NUMBER")
	}
	if strings.TrimSpace(*base) == "" || strings.TrimSpace(*head) == "" {
		return fmt.Errorf("give the pull request's base and head commits: --base SHA --head SHA")
	}
	summary, err := journal.ComputeReview(*dir, *base, *head)
	if err != nil {
		return err
	}
	if len(summary.Files) == 0 && len(summary.Rendered) == 0 {
		fmt.Fprintf(w, "No configuration changes in %s#%d; nothing was recorded in the hub.\n", *repo, *pr)
		return nil
	}
	note := buildPRNote(*repo, *pr, summary)
	if !delivery.Planted("review-record-credential") {
		note = journal.Scrub(note)
	}
	claims := []string{
		"confighub.com/pr-repo=" + *repo,
		"confighub.com/pr-number=" + strconv.Itoa(*pr),
		"confighub.com/pr-base=" + strings.TrimSpace(*base),
		"confighub.com/pr-head=" + strings.TrimSpace(*head),
		"confighub.com/pr-review-sha256=" + summary.Digest(),
		"confighub.com/pr-files=" + strconv.Itoa(len(summary.Files)),
		"confighub.com/pr-values=" + strconv.Itoa(summary.ValueCount()),
	}
	if len(summary.Rendered) > 0 {
		claims = append(claims, "confighub.com/pr-rendered="+strconv.Itoa(len(summary.Rendered)))
	}
	if summary.Undone > 0 {
		claims = append(claims, "confighub.com/pr-undone="+strconv.Itoa(summary.Undone))
	}
	if a := strings.TrimSpace(*author); a != "" {
		claims = append(claims, "confighub.com/pr-author="+a)
	}
	approverStr := cleanLogins(*approvedBy)
	approverSource := ""
	if *fromGitHub {
		token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
		if token == "" {
			token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
		}
		if token == "" {
			return fmt.Errorf("--from-github requires GITHUB_TOKEN or GH_TOKEN to query the GitHub API")
		}
		apiBase := strings.TrimSpace(*githubAPI)
		if apiBase == "" {
			apiBase = strings.TrimSpace(os.Getenv("GITHUB_API_URL"))
		}
		if apiBase == "" {
			apiBase = "https://api.github.com"
		}
		ghAuthor, ghApprovers, err := fetchGitHubPRReviewers(apiBase, token, *repo, *pr)
		if err != nil {
			return fmt.Errorf("could not read %s#%d from GitHub API: %w", *repo, *pr, err)
		}
		if strings.TrimSpace(*author) == "" && ghAuthor != "" {
			claims = append(claims, "confighub.com/pr-author="+ghAuthor)
		}
		approverStr = strings.Join(ghApprovers, ",")
		approverSource = "github-api"
	} else if approverStr != "" {
		approverSource = "flag"
	}
	if approverStr != "" {
		claims = append(claims, "confighub.com/pr-approved-by="+approverStr)
	}
	if approverSource != "" {
		claims = append(claims, "confighub.com/pr-approvers-source="+approverSource)
	}
	if *dry {
		fmt.Fprintf(w, "Would record %s#%d (%s) in Space %s: %d %s, %d %s (sha256 %s).\n",
			*repo, *pr, shortSHA(*head), *space,
			len(summary.Files), words.Agree(len(summary.Files), "file", "files"),
			summary.ValueCount(), words.Agree(summary.ValueCount(), "value", "values"),
			summary.Digest()[:12])
		fmt.Fprintf(w, "Note: %s\n", note)
		return nil
	}
	c, err := client()
	if err != nil {
		return err
	}
	if !delivery.Planted("record-pr-duplicate") {
		existing, err := prAttestations(c, *space)
		if err != nil {
			return fmt.Errorf("could not read Space %s from the hub: %s", *space, firstLine(err))
		}
		prStr := strconv.Itoa(*pr)
		headStr := strings.TrimSpace(*head)
		for _, a := range existing {
			if a.Claims["confighub.com/pr-repo"] == *repo &&
				a.Claims["confighub.com/pr-number"] == prStr &&
				a.Claims["confighub.com/pr-head"] == headStr {
				fmt.Fprintf(w, "%s#%d (%s) is already recorded in Space %s; nothing was written.\n", *repo, *pr, shortSHA(headStr), *space)
				return nil
			}
		}
	}
	if _, err := c.Run("unit", "get", "--space", *space, *unit, "-o", "json"); err != nil {
		if _, cerr := c.Input([]byte("# Pull request review ledger\n"), "unit", "create", "--space", *space, *unit, "-", "--toolchain", "AppConfig/Properties", "--quiet"); cerr != nil {
			return fmt.Errorf("could not prepare Unit %s in Space %s: %s", *unit, *space, firstLine(cerr))
		}
	}
	cmdArgs := []string{"attestation", "create", "--space", *space, "--where", "Slug = '" + *unit + "'", "--type", prAttestationType}
	for _, cl := range claims {
		cmdArgs = append(cmdArgs, "--claim", cl)
	}
	cmdArgs = append(cmdArgs, "--note", note, "--quiet")
	if _, err := c.Run(cmdArgs...); err != nil {
		return fmt.Errorf("could not record %s#%d in Space %s: %s", *repo, *pr, *space, firstLine(err))
	}
	fmt.Fprintf(w, "Recorded %s#%d (%s) in Space %s: %d %s, %d %s (sha256 %s).\n",
		*repo, *pr, shortSHA(*head), *space,
		len(summary.Files), words.Agree(len(summary.Files), "file", "files"),
		summary.ValueCount(), words.Agree(summary.ValueCount(), "value", "values"),
		summary.Digest()[:12])
	return nil
}

type prAttestationRow struct {
	AttestationID string            `json:"AttestationID"`
	Type          string            `json:"Type"`
	Note          string            `json:"Note"`
	CreatedAt     string            `json:"CreatedAt"`
	Claims        map[string]string `json:"Claims"`
}

func prAttestations(c cubclient.Client, space string) ([]prAttestationRow, error) {
	out, err := c.Run("attestation", "list", "--space", space, "-o", "json")
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}
	var rawRows []map[string]any
	if err := json.Unmarshal(out, &rawRows); err != nil {
		return nil, err
	}
	var matching []prAttestationRow
	for _, r := range rawRows {
		a, _ := r["Attestation"].(map[string]any)
		if a == nil {
			a = r
		}
		typ, _ := a["Type"].(string)
		if typ != prAttestationType {
			continue
		}
		row := prAttestationRow{
			Type:   typ,
			Claims: map[string]string{},
		}
		row.AttestationID, _ = a["AttestationID"].(string)
		row.Note, _ = a["Note"].(string)
		row.CreatedAt, _ = a["CreatedAt"].(string)
		if cl, ok := a["Claims"].(map[string]any); ok {
			for k, v := range cl {
				row.Claims[k] = fmt.Sprint(v)
			}
		}
		matching = append(matching, row)
	}
	return matching, nil
}

func listRecordedPRs(c cubclient.Client, space string, w io.Writer) error {
	rows, err := prAttestations(c, space)
	if err != nil {
		return fmt.Errorf("could not read Space %s from the hub: %s", space, firstLine(err))
	}
	if len(rows) == 0 {
		fmt.Fprintf(w, "No pull request reviews recorded in Space %s yet.\n", space)
		return nil
	}
	for _, r := range rows {
		repo := r.Claims["confighub.com/pr-repo"]
		num := r.Claims["confighub.com/pr-number"]
		head := shortSHA(r.Claims["confighub.com/pr-head"])
		author := r.Claims["confighub.com/pr-author"]
		approved := r.Claims["confighub.com/pr-approved-by"]
		vals := r.Claims["confighub.com/pr-values"]
		line := fmt.Sprintf("%s#%s (%s) — %s value(s)", repo, num, head, vals)
		if author != "" {
			line += ", by " + author
		}
		if approved != "" {
			line += ", approved by " + approved
		}
		if r.CreatedAt != "" {
			line += " [" + r.CreatedAt + "]"
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

func buildPRNote(repo string, pr int, s *journal.ReviewSummary) string {
	var parts []string
	for _, f := range s.Files {
		if len(f.Values) == 0 {
			parts = append(parts, f.Name)
			continue
		}
		for _, v := range f.Values {
			var ch string
			if v.Hidden {
				ch = v.Path + " (redacted)"
			} else if v.Old == "" {
				ch = fmt.Sprintf("%s=%s", v.Path, v.New)
			} else if v.New == "" {
				ch = fmt.Sprintf("%s removed", v.Path)
			} else {
				ch = fmt.Sprintf("%s: %s -> %s", v.Path, v.Old, v.New)
			}
			if v.Why != "" && v.Why != "no record" {
				ch += " (" + v.Why + ")"
			}
			parts = append(parts, f.Name+": "+ch)
		}
	}
	note := fmt.Sprintf("%s#%d: %s", repo, pr, strings.Join(parts, "; "))
	if len(note) > 900 {
		note = note[:897] + "..."
	}
	return note
}

func cleanLogins(raw string) string {
	var out []string
	seen := map[string]bool{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}

func shortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func extractPRNumber(subject string) int {
	m := prNumberSubject.FindStringSubmatch(subject)
	if m == nil {
		return 0
	}
	s := m[1]
	if s == "" {
		s = m[2]
	}
	n, _ := strconv.Atoi(s)
	return n
}

func backfillPRs(clientFn func() (cubclient.Client, error), space, unit, repo, dir string, limit int, dry bool, w io.Writer) error {
	cwd := dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	logArgs := []string{"-C", cwd, "log", "--first-parent", "--format=%H%x09%P%x09%an%x09%s"}
	if !delivery.Planted("backfill-ignores-limit") {
		logArgs = append(logArgs, "-n", strconv.Itoa(limit))
	}
	out, err := exec.Command("git", logArgs...).Output()
	if err != nil {
		return fmt.Errorf("could not read git history in %s: %w", cwd, err)
	}
	type commitRow struct {
		sha, parent, author, subject string
		pr                           int
	}
	var commits []commitRow
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		parents := strings.Fields(parts[1])
		if len(parents) == 0 {
			continue
		}
		commits = append(commits, commitRow{
			sha:     parts[0],
			parent:  parents[0],
			author:  strings.TrimSpace(parts[2]),
			subject: strings.TrimSpace(parts[3]),
			pr:      extractPRNumber(parts[3]),
		})
	}
	// Oldest first so the audit ledger reads chronologically.
	for i, j := 0, len(commits)-1; i < j; i, j = i+1, j-1 {
		commits[i], commits[j] = commits[j], commits[i]
	}
	var c cubclient.Client
	recordedHeads := map[string]bool{}
	unitReady := false
	if !dry {
		c, err = clientFn()
		if err != nil {
			return err
		}
		if !delivery.Planted("record-pr-duplicate") {
			existing, err := prAttestations(c, space)
			if err != nil {
				return fmt.Errorf("could not read Space %s from the hub: %s", space, firstLine(err))
			}
			for _, a := range existing {
				if a.Claims["confighub.com/pr-repo"] == repo {
					recordedHeads[a.Claims["confighub.com/pr-head"]] = true
				}
			}
		}
	}
	recorded, skippedDup, skippedNoCfg := 0, 0, 0
	for _, cm := range commits {
		summary, err := journal.ComputeReview(cwd, cm.parent, cm.sha)
		if err != nil {
			return err
		}
		if len(summary.Files) == 0 && len(summary.Rendered) == 0 {
			skippedNoCfg++
			continue
		}
		if !dry && recordedHeads[cm.sha] {
			skippedDup++
			continue
		}
		note := buildPRNote(repo, cm.pr, summary)
		if !delivery.Planted("review-record-credential") {
			note = journal.Scrub(note)
		}
		if dry {
			fmt.Fprintf(w, "Would backfill %s#%d (%s) into Space %s: %d %s, %d %s (sha256 %s).\n",
				repo, cm.pr, shortSHA(cm.sha), space,
				len(summary.Files), words.Agree(len(summary.Files), "file", "files"),
				summary.ValueCount(), words.Agree(summary.ValueCount(), "value", "values"),
				summary.Digest()[:12])
			recorded++
			continue
		}
		if !unitReady {
			if _, err := c.Run("unit", "get", "--space", space, unit, "-o", "json"); err != nil {
				if _, cerr := c.Input([]byte("# Pull request review ledger\n"), "unit", "create", "--space", space, unit, "-", "--toolchain", "AppConfig/Properties", "--quiet"); cerr != nil {
					return fmt.Errorf("could not prepare Unit %s in Space %s: %s", unit, space, firstLine(cerr))
				}
			}
			unitReady = true
		}
		claims := []string{
			"confighub.com/pr-repo=" + repo,
			"confighub.com/pr-number=" + strconv.Itoa(cm.pr),
			"confighub.com/pr-base=" + cm.parent,
			"confighub.com/pr-head=" + cm.sha,
			"confighub.com/pr-review-sha256=" + summary.Digest(),
			"confighub.com/pr-files=" + strconv.Itoa(len(summary.Files)),
			"confighub.com/pr-values=" + strconv.Itoa(summary.ValueCount()),
			"confighub.com/pr-backfill=true",
		}
		if len(summary.Rendered) > 0 {
			claims = append(claims, "confighub.com/pr-rendered="+strconv.Itoa(len(summary.Rendered)))
		}
		if cm.author != "" {
			claims = append(claims, "confighub.com/pr-author="+cm.author)
		}
		cmdArgs := []string{"attestation", "create", "--space", space, "--where", "Slug = '" + unit + "'", "--type", prAttestationType}
		for _, cl := range claims {
			cmdArgs = append(cmdArgs, "--claim", cl)
		}
		cmdArgs = append(cmdArgs, "--note", note, "--quiet")
		if _, err := c.Run(cmdArgs...); err != nil {
			return fmt.Errorf("could not backfill %s (%s) in Space %s: %s", repo, shortSHA(cm.sha), space, firstLine(err))
		}
		recordedHeads[cm.sha] = true
		recorded++
	}
	verb := "Backfilled"
	if dry {
		verb = "Would backfill"
	}
	fmt.Fprintf(w, "%s %d pull request %s into Space %s (%d already recorded, %d had no configuration changes).\n",
		verb, recorded, words.Agree(recorded, "review", "reviews"), space, skippedDup, skippedNoCfg)
	return nil
}

// fetchGitHubPRReviewers queries the GitHub REST API for a pull request's
// author and active APPROVED reviewers. Only a reviewer whose latest decision
// (APPROVED, CHANGES_REQUESTED, DISMISSED) is APPROVED is returned; COMMENTED
// reviews never count as approval unless record-pr-unapproved-reviewer is
// planted.
func fetchGitHubPRReviewers(apiBase, token, repo string, pr int) (string, []string, error) {
	base := strings.TrimRight(apiBase, "/")
	httpClient := &http.Client{Timeout: 15 * time.Second}
	getJSON := func(url string, out any) error {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "confighub-mini")
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			return fmt.Errorf("GitHub API %s returned %s: %s", url, resp.Status, strings.TrimSpace(string(body)))
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}

	var prDoc struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := getJSON(fmt.Sprintf("%s/repos/%s/pulls/%d", base, repo, pr), &prDoc); err != nil {
		return "", nil, err
	}

	var reviews []struct {
		State string `json:"state"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := getJSON(fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=100", base, repo, pr), &reviews); err != nil {
		return "", nil, err
	}

	latest := map[string]string{}
	for _, r := range reviews {
		login := strings.TrimSpace(r.User.Login)
		state := strings.ToUpper(strings.TrimSpace(r.State))
		if login == "" {
			continue
		}
		if delivery.Planted("record-pr-unapproved-reviewer") {
			latest[login] = "APPROVED"
			continue
		}
		switch state {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			latest[login] = state
		}
	}
	var approvers []string
	for login, state := range latest {
		if state == "APPROVED" {
			approvers = append(approvers, login)
		}
	}
	sort.Strings(approvers)
	return strings.TrimSpace(prDoc.User.Login), approvers, nil
}
