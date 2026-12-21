// Command confighub-slack tells the person who approves a change to
// production, in the Slack thread where the work was asked for, that it waits
// for her, and answers her Approve button with the one command that records
// the approval as hers.
//
// It reads what waits with `cub mini waiting --all -o json`, and posts it with
// Slack's Web API: what the change would do to the copy it is for, the
// reason, who asked, and which agent made it. A press of Approve is answered
// to the person who pressed, and to no one else:
//
//   - the person the copy's workflow names is handed
//     `cub mini approve ORDER --from-slack CHANNEL/TS/DIGEST --yes`, to run
//     under her own sign-in. The hub records the approval as hers, with the
//     message and what it showed, and refuses it if what waits changed since;
//   - anyone else is told who may approve, and that the press approved nothing;
//   - a press on a message whose change has moved since approves nothing, and a
//     new message shows what waits now.
//
// It never approves, refuses, promotes or sets a value, and holds no right to:
// the only commands it runs are the three in commands below, each a read.
//
//	confighub-slack serve --config FILE [--listen 127.0.0.1:29098] [--every 15s]
//	confighub-slack post  --config FILE
//
// Slack's bot token and signing secret are read from SLACK_BOT_TOKEN and
// SLACK_SIGNING_SECRET in this process's own environment. Every request from
// Slack must be signed with the secret, within five minutes.
//
// Go's standard library only.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const receiptContract = "confighub.slack-receipt/v1"

// commands is every command this add-on can run, each after the configured
// cub. Each only reads.
var commands = map[string][]string{
	"waiting":      {"mini", "waiting", "--all", "-o", "json"},
	"attestations": {"attestation", "list", "--space", "{space}", "-o", "json"},
	"users":        {"user", "list", "-o", "json"},
}

const (
	maxBody    = 1 << 20
	signedFor  = 5 * time.Minute
	maxShown   = 12  // lines of a change shown in one message
	maxLine    = 300 // characters of one line from the hub
	maxReason  = 300
	cubTimeout = 60 * time.Second
)

var (
	channelRe = regexp.MustCompile(`^[A-Z0-9]{2,32}$`)
	userRe    = regexp.MustCompile(`^[UW][A-Z0-9]{1,31}$`)
	tsRe      = regexp.MustCompile(`^[0-9]{9,12}\.[0-9]{1,8}$`)
	orderRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}/[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	digestRe  = regexp.MustCompile(`^[0-9a-f]{12}$`)
	appRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

type config struct {
	SlackAPI string            `json:"slack_api"`
	Channel  string            `json:"channel"`
	Apps     []string          `json:"apps"`
	People   map[string]string `json:"people"`
	Cub      []string          `json:"cub"`
	State    string            `json:"state"`
	Receipts string            `json:"receipts"`
}

func loadConfig(path string) (*config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c config
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.SlackAPI == "" {
		c.SlackAPI = "https://slack.com/api"
	}
	if u, err := url.Parse(c.SlackAPI); err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
		return nil, fmt.Errorf("%s: slack_api must be https, or http on this machine for a stand-in", path)
	}
	if !channelRe.MatchString(c.Channel) {
		return nil, fmt.Errorf("%s: channel must be a Slack channel ID, such as C0PLAT", path)
	}
	if len(c.Apps) == 0 {
		return nil, fmt.Errorf("%s: apps names no app", path)
	}
	for _, a := range c.Apps {
		if !appRe.MatchString(a) {
			return nil, fmt.Errorf("%s: %q is not an app's name", path, a)
		}
	}
	for u := range c.People {
		if !userRe.MatchString(u) {
			return nil, fmt.Errorf("%s: %q is not a Slack user ID", path, u)
		}
	}
	if len(c.Cub) == 0 {
		c.Cub = []string{"cub"}
	}
	dir := filepath.Dir(path)
	if c.State == "" {
		c.State = filepath.Join(dir, "slack-state.json")
	}
	if c.Receipts == "" {
		c.Receipts = filepath.Join(dir, "slack-receipts.jsonl")
	}
	return &c, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// What the hub says waits --------------------------------------------------

type waiting struct {
	Order       string   `json:"order"`
	For         []string `json:"for"`
	Reason      string   `json:"reason"`
	MadeBy      string   `json:"made_by"`
	MadeByAgent bool     `json:"made_by_agent"`
	Shows       []string `json:"shows"`
	Approvers   []string `json:"approvers"`
	Digest      string   `json:"digest"`
	Approvable  bool     `json:"approvable"`
}

// State ----------------------------------------------------------------------

type request struct {
	Channel string `json:"channel"`
	Thread  string `json:"thread"`
	User    string `json:"user"`
	At      string `json:"at"`
}

type posted struct {
	Channel string `json:"channel"`
	TS      string `json:"ts"`
	Thread  string `json:"thread,omitempty"`
	Digest  string `json:"digest"`
	Text    string `json:"text"`
	Closed  bool   `json:"closed,omitempty"`
}

type state struct {
	Requests map[string]request  `json:"requests"`
	Posted   map[string][]posted `json:"posted"`
}

// addon is one running add-on. Every change to its state, and every post,
// is made holding mu and a lock on the state file, so that `post` and `serve`
// at once never post the same change twice.
type addon struct {
	cfg    *config
	token  string
	secret []byte
	now    func() time.Time
	client *http.Client
	mu     sync.Mutex
	run    func(which string, names map[string]string) ([]byte, error)
	// later runs work after Slack's request is answered, which Slack wants
	// within three seconds.
	later func(func())
}

func newAddon(cfg *config) *addon {
	a := &addon{cfg: cfg, token: os.Getenv("SLACK_BOT_TOKEN"), secret: []byte(os.Getenv("SLACK_SIGNING_SECRET")), now: time.Now,
		client: &http.Client{Timeout: 20 * time.Second}}
	a.run = a.cub
	a.later = func(f func()) { go f() }
	return a
}

func (a *addon) cub(which string, names map[string]string) ([]byte, error) {
	argv := append([]string{}, a.cfg.Cub...)
	for _, part := range commands[which] {
		if strings.HasPrefix(part, "{") {
			part = names[strings.Trim(part, "{}")]
		}
		argv = append(argv, part)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cubTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %v: %s", which, err, oneLine(errs.String(), 300))
	}
	return out.Bytes(), nil
}

func (a *addon) withState(f func(*state) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	lock, err := os.OpenFile(a.cfg.State+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	s := &state{Requests: map[string]request{}, Posted: map[string][]posted{}}
	if b, err := os.ReadFile(a.cfg.State); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			return fmt.Errorf("%s: %w", a.cfg.State, err)
		}
		if s.Requests == nil {
			s.Requests = map[string]request{}
		}
		if s.Posted == nil {
			s.Posted = map[string][]posted{}
		}
	}
	ferr := f(s)
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.cfg.State + ".new"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.cfg.State); err != nil {
		return err
	}
	return ferr
}

// receipt is what the add-on keeps of each thing it did: no message text, and
// of Slack only IDs.
func (a *addon) receipt(kind string, fields map[string]any) {
	r := map[string]any{"contract": receiptContract, "at": a.now().UTC().Format(time.RFC3339), "kind": kind}
	for k, v := range fields {
		r[k] = v
	}
	b, _ := json.Marshal(r)
	f, err := os.OpenFile(a.cfg.Receipts, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Text -----------------------------------------------------------------------

// oneLine is text on one line, with no control or format characters, cut to a
// number of characters.
func oneLine(text string, limit int) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		case r == utf8.RuneError || !unicode.IsGraphic(r) || unicode.In(r, unicode.Cf, unicode.Co):
		default:
			b.WriteRune(r)
		}
	}
	text = strings.Join(strings.Fields(b.String()), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

// quoted is text from the hub, which an agent may have written, made safe to
// show in Slack: one line, and no mention, link or formatting Slack would act
// on. Slack reads &, < and > as markup; the rest is kept literal by a code span.
func quoted(text string, limit int) string {
	text = oneLine(text, limit)
	text = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "`", "'").Replace(text)
	return "`" + text + "`"
}

func mention(user string) string { return "<@" + user + ">" }

// slackOf is the Slack user a hub user name is linked to in the settings.
func (a *addon) slackOf(hubUser string) string {
	var found []string
	for s, h := range a.cfg.People {
		if h == hubUser {
			found = append(found, s)
		}
	}
	sort.Strings(found)
	if len(found) == 0 {
		return ""
	}
	return found[0]
}

// whoMay names who may approve, by Slack mention where linked.
func (a *addon) whoMay(w waiting) string {
	var names []string
	for _, h := range w.Approvers {
		if s := a.slackOf(h); s != "" {
			names = append(names, mention(s))
		} else {
			names = append(names, quoted(h, 80))
		}
	}
	if len(names) == 0 {
		return "the people its approval names"
	}
	return strings.Join(names, " or ")
}

func copies(w waiting) string {
	var out []string
	for _, sp := range w.For {
		name := sp
		switch {
		case strings.HasSuffix(sp, "-live"):
			name = "production (" + sp + ")"
		case strings.HasSuffix(sp, "-staging"):
			name = "staging (" + sp + ")"
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		return "a copy"
	}
	return strings.Join(out, " and ")
}

// message is what the thread is told of a change that waits: what it would do
// to the copy, why, who asked, which agent made it, and who may approve.
func (a *addon) message(w waiting, asked *request, again bool) string {
	var b strings.Builder
	if again {
		b.WriteString("What waits changed since the message above, which approves nothing now. This is what waits:\n")
	}
	fmt.Fprintf(&b, "A change to %s waits for approval", copies(w))
	if w.Reason != "" {
		b.WriteString(": " + quoted(w.Reason, maxReason))
	}
	b.WriteString(".\nApproving it changes:")
	for i, l := range w.Shows {
		if i == maxShown {
			fmt.Fprintf(&b, "\n• and %d more lines: cub mini waiting shows them all", len(w.Shows)-maxShown)
			break
		}
		b.WriteString("\n• " + quoted(l, maxLine))
	}
	b.WriteString("\n")
	if asked != nil {
		fmt.Fprintf(&b, "Asked for by %s in this thread. ", mention(asked.User))
	}
	switch {
	case w.MadeBy != "" && w.MadeByAgent:
		fmt.Fprintf(&b, "Made by the agent %s, on a key of its own, which cannot approve it.\n", quoted(w.MadeBy, 80))
	case w.MadeBy != "":
		fmt.Fprintf(&b, "Made by %s.\n", quoted(w.MadeBy, 80))
	default:
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Only %s may approve it. Approve hands you one command that records the approval as yours, under your own sign-in; nothing is approved until you run it.\nWant the same approval gate on your own app? https://github.com/confighubai/confighub-mini-plugin", a.whoMay(w))
	return b.String()
}

// Slack's Web API --------------------------------------------------------------

func (a *addon) slack(method string, body map[string]any) (map[string]any, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", strings.TrimRight(a.cfg.SlackAPI, "/")+"/"+method, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("slack %s: %w", method, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&out); err != nil {
		return nil, fmt.Errorf("slack %s: HTTP %d", method, resp.StatusCode)
	}
	if ok, _ := out["ok"].(bool); !ok {
		return out, fmt.Errorf("slack %s: %v", method, out["error"])
	}
	return out, nil
}

func blocks(text string, w *waiting) []any {
	out := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}}
	if w != nil {
		out = append(out, map[string]any{"type": "actions", "elements": []any{map[string]any{
			"type": "button", "style": "primary", "action_id": "approve",
			"text":  map[string]any{"type": "plain_text", "text": "Approve"},
			"value": w.Order + " " + w.Digest,
		}}})
	}
	return out
}

func (a *addon) ephemeral(channel, thread, user, text string) {
	body := map[string]any{"channel": channel, "user": user, "text": text, "blocks": blocks(text, nil)}
	if thread != "" {
		body["thread_ts"] = thread
	}
	if _, err := a.slack("chat.postEphemeral", body); err != nil {
		fmt.Fprintln(os.Stderr, "confighub-slack:", err)
	}
}

// Posting what waits -----------------------------------------------------------

func (a *addon) readWaiting() ([]waiting, error) {
	out, err := a.run("waiting", nil)
	if err != nil {
		return nil, err
	}
	var got struct {
		Contract string    `json:"contract"`
		Waiting  []waiting `json:"waiting"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.Contract != "confighub.waiting/v1" {
		return nil, errors.New("cub mini waiting -o json did not give confighub.waiting/v1; this add-on needs confighub mini with it")
	}
	var ok []waiting
	for _, w := range got.Waiting {
		if orderRe.MatchString(w.Order) && digestRe.MatchString(w.Digest) {
			ok = append(ok, w)
		}
	}
	return ok, nil
}

func appOf(order string) string {
	base, _, _ := strings.Cut(order, "/")
	return strings.TrimSuffix(base, "-base")
}

func (a *addon) known(app string) bool {
	for _, x := range a.cfg.Apps {
		if x == app {
			return true
		}
	}
	return false
}

// Post tells of each change that waits and has not been told as it is now, and
// closes the message of each that waits no longer.
func (a *addon) Post() error {
	ws, err := a.readWaiting()
	if err != nil {
		return err
	}
	return a.withState(func(s *state) error {
		now := map[string]waiting{}
		for _, w := range ws {
			if !w.Approvable || !a.known(appOf(w.Order)) {
				continue
			}
			now[w.Order] = w
			if err := a.tell(s, w); err != nil {
				return err
			}
		}
		for order, ps := range s.Posted {
			if _, ok := now[order]; ok {
				continue
			}
			for i := range ps {
				if !ps[i].Closed {
					a.close(order, &ps[i])
				}
			}
		}
		return nil
	})
}

// tell posts w unless its newest message shows it as it is now. A message that
// shows it as it was is marked as approving nothing.
func (a *addon) tell(s *state, w waiting) error {
	ps := s.Posted[w.Order]
	again := false
	for i := range ps {
		if ps[i].Closed {
			continue
		}
		if ps[i].Digest == w.Digest {
			return nil
		}
		a.supersede(&ps[i])
		again = true
	}
	s.Posted[w.Order] = ps
	var asked *request
	if r, ok := s.Requests[appOf(w.Order)]; ok {
		asked = &r
	}
	text := a.message(w, asked, again)
	var where []posted
	switch {
	case asked != nil:
		where = append(where, posted{Channel: asked.Channel, Thread: asked.Thread})
	default:
		// No thread asked for it: each person who may approve, in a message of
		// their own, or the team's channel when none is linked.
		for _, h := range w.Approvers {
			if u := a.slackOf(h); u != "" {
				where = append(where, posted{Channel: u})
			}
		}
		if len(where) == 0 {
			where = append(where, posted{Channel: a.cfg.Channel})
		}
	}
	for _, p := range where {
		body := map[string]any{"channel": p.Channel, "text": text, "blocks": blocks(text, &w), "unfurl_links": false}
		if p.Thread != "" {
			body["thread_ts"] = p.Thread
		}
		out, err := a.slack("chat.postMessage", body)
		if err != nil {
			return err
		}
		ts, _ := out["ts"].(string)
		ch, _ := out["channel"].(string)
		if !tsRe.MatchString(ts) {
			return fmt.Errorf("slack chat.postMessage gave no message timestamp")
		}
		if channelRe.MatchString(ch) {
			p.Channel = ch
		}
		p.TS, p.Digest, p.Text = ts, w.Digest, text
		s.Posted[w.Order] = append(s.Posted[w.Order], p)
		a.receipt("told", map[string]any{"order": w.Order, "channel": p.Channel, "ts": ts, "digest": w.Digest})
	}
	return nil
}

func (a *addon) supersede(p *posted) {
	text := "Changed since this message: it approves nothing now. A newer message shows what waits.\n~" + strings.SplitN(p.Text, "\n", 2)[0] + "~"
	if _, err := a.slack("chat.update", map[string]any{"channel": p.Channel, "ts": p.TS, "text": text, "blocks": blocks(text, nil)}); err != nil {
		fmt.Fprintln(os.Stderr, "confighub-slack:", err)
	}
	p.Closed = true
}

// close marks the message of a change that waits no longer, and says who
// approved it where the hub records an approval of it from this message.
func (a *addon) close(order string, p *posted) {
	base, _, _ := strings.Cut(order, "/")
	said := "This change no longer waits for approval. Its record in the hub: cub mini receipts " + strings.TrimSuffix(base, "-base") + "-live"
	if who, ok := a.approvedFrom(base, order, p); ok {
		said = "Approved in the hub by " + who + ", from this message, under their own sign-in."
	}
	text := said + "\n~" + strings.SplitN(p.Text, "\n", 2)[0] + "~"
	if _, err := a.slack("chat.update", map[string]any{"channel": p.Channel, "ts": p.TS, "text": text, "blocks": blocks(text, nil)}); err != nil {
		fmt.Fprintln(os.Stderr, "confighub-slack:", err)
	}
	p.Closed = true
	a.receipt("closed", map[string]any{"order": order, "channel": p.Channel, "ts": p.TS})
}

// approvedFrom is who the hub records as approving order from this message:
// an Approval whose claims name the order and the message.
func (a *addon) approvedFrom(base, order string, p *posted) (string, bool) {
	out, err := a.run("attestations", map[string]string{"space": base})
	if err != nil {
		return "", false
	}
	var rows []map[string]any
	if json.Unmarshal(out, &rows) != nil {
		return "", false
	}
	from := "slack:" + p.Channel + "/" + p.TS
	for _, r := range rows {
		at, _ := r["Attestation"].(map[string]any)
		if at == nil {
			at = r
		}
		claims, _ := at["Claims"].(map[string]any)
		if at["Type"] != "Approval" || claims["confighub.com/change-order"] != order || claims["confighub.com/given-from"] != from {
			continue
		}
		id, _ := at["UserID"].(string)
		name := a.userName(id)
		if s := a.slackOf(name); s != "" {
			return mention(s), true
		}
		return quoted(name, 80), true
	}
	return "", false
}

func (a *addon) userName(id string) string {
	out, err := a.run("users", nil)
	if err != nil {
		return id
	}
	var rows []map[string]any
	_ = json.Unmarshal(out, &rows)
	for _, r := range rows {
		u, _ := r["User"].(map[string]any)
		if u == nil {
			u = r
		}
		if u["UserID"] == id {
			if n, _ := u["Username"].(string); n != "" {
				return n
			}
		}
	}
	return id
}

// Requests from Slack ------------------------------------------------------------

func (a *addon) verified(r *http.Request, body []byte) bool {
	if len(a.secret) == 0 {
		return false
	}
	ts := r.Header.Get("X-Slack-Request-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := a.now().Sub(time.Unix(sec, 0)); d > signedFor || d < -signedFor {
		return false
	}
	mac := hmac.New(sha256.New, a.secret)
	fmt.Fprintf(mac, "v0:%s:%s", ts, body)
	want := "v0=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(r.Header.Get("X-Slack-Signature")))
}

// ServeHTTP takes Slack's requests: events, for where work is asked for, and
// presses of Approve. Each must be signed.
func (a *addon) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "POST only", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(rw, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !a.verified(r, body) {
		a.receipt("refused", map[string]any{"why": "not signed by Slack"})
		http.Error(rw, "not signed by Slack", http.StatusUnauthorized)
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		form, err := url.ParseQuery(string(body))
		if err != nil {
			http.Error(rw, "bad form", http.StatusBadRequest)
			return
		}
		var p press
		if err := json.Unmarshal([]byte(form.Get("payload")), &p); err != nil || p.Type != "block_actions" {
			http.Error(rw, "not a press", http.StatusBadRequest)
			return
		}
		rw.WriteHeader(http.StatusOK)
		a.later(func() { a.Press(p) })
		return
	}
	var ev struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Event     struct {
			Type     string `json:"type"`
			User     string `json:"user"`
			BotID    string `json:"bot_id"`
			Text     string `json:"text"`
			Channel  string `json:"channel"`
			TS       string `json:"ts"`
			ThreadTS string `json:"thread_ts"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(rw, "not an event", http.StatusBadRequest)
		return
	}
	if ev.Type == "url_verification" {
		rw.Header().Set("Content-Type", "text/plain")
		_, _ = rw.Write([]byte(ev.Challenge))
		return
	}
	rw.WriteHeader(http.StatusOK)
	e := ev.Event
	if ev.Type != "event_callback" || (e.Type != "app_mention" && e.Type != "message") || e.BotID != "" ||
		e.Channel != a.cfg.Channel || !userRe.MatchString(e.User) || !tsRe.MatchString(e.TS) {
		return
	}
	thread := e.TS
	if tsRe.MatchString(e.ThreadTS) {
		thread = e.ThreadTS
	}
	app := a.named(e.Text)
	if app == "" {
		return
	}
	_ = a.withState(func(s *state) error {
		s.Requests[app] = request{Channel: e.Channel, Thread: thread, User: e.User, At: a.now().UTC().Format(time.RFC3339)}
		return nil
	})
	a.receipt("asked", map[string]any{"app": app, "channel": e.Channel, "thread": thread, "user": e.User})
}

// named is the first app of the settings a message names, as a word.
func (a *addon) named(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
	})
	for _, w := range words {
		if a.known(w) {
			return w
		}
	}
	return ""
}

type press struct {
	Type string `json:"type"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Message struct {
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
}

// Press answers one press of Approve, to the person who pressed only. It
// never approves: the hub records an approval only from the person's own
// sign-in.
func (a *addon) Press(p press) string {
	user, channel, ts, thread := p.User.ID, p.Channel.ID, p.Message.TS, p.Message.ThreadTS
	if !userRe.MatchString(user) || !channelRe.MatchString(channel) || !tsRe.MatchString(ts) || len(p.Actions) != 1 || p.Actions[0].ActionID != "approve" {
		return "ignored"
	}
	if !tsRe.MatchString(thread) {
		thread = ""
	}
	order, digest, _ := strings.Cut(p.Actions[0].Value, " ")
	if !orderRe.MatchString(order) || !digestRe.MatchString(digest) {
		return "ignored"
	}
	say := func(outcome, text string) string {
		a.ephemeral(channel, thread, user, text)
		a.receipt("pressed", map[string]any{"order": order, "user": user, "channel": channel, "ts": ts, "outcome": outcome})
		return outcome
	}
	// The message pressed must be one this add-on posted for that order, as it
	// showed it.
	var mine *posted
	_ = a.withState(func(s *state) error {
		for _, q := range s.Posted[order] {
			if q.Channel == channel && q.TS == ts && q.Digest == digest {
				q := q
				mine = &q
			}
		}
		return nil
	})
	if mine == nil {
		return say("unknown-message", "This button is not on a message this add-on posted, so your press approved nothing.")
	}
	ws, err := a.readWaiting()
	if err != nil {
		return say("hub-unreachable", "The hub could not be read just now, so your press approved nothing. Try again shortly.")
	}
	var w *waiting
	for i := range ws {
		if ws[i].Order == order {
			w = &ws[i]
		}
	}
	if w == nil || !w.Approvable {
		return say("not-waiting", "This change no longer waits for approval, so your press approved nothing.")
	}
	hubUser := a.cfg.People[user]
	may := false
	for _, h := range w.Approvers {
		if h == hubUser && hubUser != "" {
			may = true
		}
	}
	if !may {
		why := "Only " + a.whoMay(*w) + " may approve this change to " + copies(*w) + ", so your press approved nothing."
		if hubUser == "" {
			why += " Your Slack account is not linked to anyone on the hub in this add-on's settings."
		}
		return say("refused", why)
	}
	if w.Digest != digest {
		_ = a.withState(func(s *state) error { return a.tell(s, *w) })
		return say("changed", "What waits changed since this message, so your press approved nothing. A new message shows what waits now.")
	}
	command := fmt.Sprintf("cub mini approve %s --from-slack %s/%s/%s --yes", order, channel, ts, digest)
	return say("handed", "To approve it as yourself, run this in your own terminal, signed in to the hub as you:\n```"+command+"```\n"+
		"The hub records the approval as yours, with this message and what it showed, and refuses it if what waits has changed since. Nothing is approved until you run it.")
}

// Commands ----------------------------------------------------------------------

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	path := flags.String("config", "", "the add-on's settings, a JSON file")
	listen := flags.String("listen", "127.0.0.1:29098", "where Slack's requests arrive")
	every := flags.Duration("every", 15*time.Second, "how often what waits is read")
	_ = flags.Parse(os.Args[2:])
	if *path == "" {
		usage()
	}
	cfg, err := loadConfig(*path)
	if err != nil {
		fail(err)
	}
	a := newAddon(cfg)
	if a.token == "" {
		fail(errors.New("set SLACK_BOT_TOKEN in this process's environment"))
	}
	switch os.Args[1] {
	case "post":
		if err := a.Post(); err != nil {
			fail(err)
		}
	case "serve":
		if len(a.secret) == 0 {
			fail(errors.New("set SLACK_SIGNING_SECRET in this process's environment: every request from Slack is checked with it"))
		}
		go func() {
			for {
				if err := a.Post(); err != nil {
					fmt.Fprintln(os.Stderr, "confighub-slack:", err)
				}
				time.Sleep(*every)
			}
		}()
		srv := &http.Server{Addr: *listen, Handler: a, ReadHeaderTimeout: 10 * time.Second}
		fmt.Printf("confighub-slack: taking Slack's requests on %s, and reading what waits every %s\n", *listen, *every)
		fail(srv.ListenAndServe())
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: confighub-slack serve --config FILE [--listen 127.0.0.1:29098] [--every 15s]\n       confighub-slack post --config FILE")
	os.Exit(2)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "confighub-slack:", err)
	os.Exit(1)
}
