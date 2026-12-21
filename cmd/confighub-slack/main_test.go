package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// slackCall is one call the add-on made to Slack's Web API.
type slackCall struct {
	Method string
	Body   map[string]any
}

// fakeSlack stands in for Slack's Web API and writes down every call.
type fakeSlack struct {
	mu    sync.Mutex
	calls []slackCall
	n     int
}

func (f *fakeSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer xoxb-test" {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	f.calls = append(f.calls, slackCall{method, body})
	f.n++
	ch, _ := body["channel"].(string)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "channel": ch, "ts": fmt.Sprintf("1731600000.%06d", f.n)})
}

func (f *fakeSlack) of(method string) []slackCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []slackCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func text(c slackCall) string { s, _ := c.Body["text"].(string); return s }

// hub stands in for cub: what waits, the approvals recorded and the people,
// and every command the add-on ran.
type hub struct {
	mu           sync.Mutex
	waiting      []map[string]any
	attestations []map[string]any
	ran          []string
}

func (h *hub) run(which string, names map[string]string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ran = append(h.ran, which)
	switch which {
	case "waiting":
		return json.Marshal(map[string]any{"contract": "confighub.waiting/v1", "waiting": h.waiting})
	case "attestations":
		return json.Marshal(h.attestations)
	case "users":
		return []byte(`[{"User":{"UserID":"u-priya","Username":"admin@local.confighub.dev"}},{"User":{"UserID":"u-dana","Username":"dana"}}]`), nil
	}
	return nil, fmt.Errorf("not a command of this add-on: %s", which)
}

func order(digest, reason string) map[string]any {
	return map[string]any{"order": "api-base/upload-1", "for": []string{"api-live"}, "reason": reason, "made_by": "bot", "made_by_agent": true,
		"shows": []string{"api: Deployment/api/spec.replicas: 2 → 4"}, "approvers": []string{"admin@local.confighub.dev"}, "digest": digest, "approvable": true}
}

const secret = "test-signing-secret"

func setup(t *testing.T) (*addon, *fakeSlack, *hub) {
	t.Helper()
	slack := &fakeSlack{}
	srv := httptest.NewServer(slack)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg := &config{SlackAPI: srv.URL + "/api", Channel: "C0PLAT", Apps: []string{"api"},
		People: map[string]string{"U0PRIYA": "admin@local.confighub.dev", "U0DANA": "dana"},
		Cub:    []string{"cub"}, State: filepath.Join(dir, "state.json"), Receipts: filepath.Join(dir, "receipts.jsonl")}
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-test")
	t.Setenv("SLACK_SIGNING_SECRET", secret)
	a := newAddon(cfg)
	h := &hub{waiting: []map[string]any{order("aaaaaaaaaaaa", "Four for Friday's sale")}}
	a.run = h.run
	a.later = func(f func()) { f() }
	return a, slack, h
}

func signed(t *testing.T, a *addon, body, kind string, at time.Time) *http.Request {
	t.Helper()
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.Header.Set("Content-Type", kind)
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "v0:%s:%s", ts, body)
	r.Header.Set("X-Slack-Request-Timestamp", ts)
	r.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	return r
}

func ask(t *testing.T, a *addon, user, words string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"type": "event_callback", "event": map[string]any{"type": "app_mention", "user": user, "text": words, "channel": "C0PLAT", "ts": "1731590000.000100"}})
	rw := httptest.NewRecorder()
	a.ServeHTTP(rw, signed(t, a, string(body), "application/json", time.Now()))
	if rw.Code != 200 {
		t.Fatalf("an event was refused: %d", rw.Code)
	}
}

func pressOf(user, ts, value string) press {
	var p press
	p.Type = "block_actions"
	p.User.ID, p.Channel.ID, p.Message.TS, p.Message.ThreadTS = user, "C0PLAT", ts, "1731590000.000100"
	p.Actions = append(p.Actions, struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	}{"approve", value})
	return p
}

// The thread where the work was asked for is told what waits: what it would
// do to production, the reason, who asked, which agent made it, and who may
// approve. Once, however often the hub is read.
func TestTheThreadIsToldWhatWaitsOnce(t *testing.T) {
	a, slack, _ := setup(t)
	ask(t, a, "U0SAM", "<@BOT> api: four replicas for Friday's sale, please")
	for i := 0; i < 3; i++ {
		if err := a.Post(); err != nil {
			t.Fatal(err)
		}
	}
	posts := slack.of("chat.postMessage")
	if len(posts) != 1 {
		t.Fatalf("%d messages posted, want 1", len(posts))
	}
	p := posts[0]
	if p.Body["channel"] != "C0PLAT" || p.Body["thread_ts"] != "1731590000.000100" {
		t.Errorf("posted to %v, thread %v; want the thread where it was asked", p.Body["channel"], p.Body["thread_ts"])
	}
	for _, want := range []string{"production (api-live)", "Four for Friday's sale", "replicas: 2 → 4", "<@U0SAM>", "the agent `bot`", "Only <@U0PRIYA> may approve"} {
		if !strings.Contains(text(p), want) {
			t.Errorf("the message has no %q:\n%s", want, text(p))
		}
	}
	if b, _ := json.Marshal(p.Body["blocks"]); !strings.Contains(string(b), `"value":"api-base/upload-1 aaaaaaaaaaaa"`) {
		t.Errorf("the Approve button does not name the order and what it showed: %s", b)
	}
}

// With no thread, each person who may approve is told in a message of their own.
func TestWithNoThreadTheApproverIsToldDirectly(t *testing.T) {
	a, slack, _ := setup(t)
	if err := a.Post(); err != nil {
		t.Fatal(err)
	}
	posts := slack.of("chat.postMessage")
	if len(posts) != 1 || posts[0].Body["channel"] != "U0PRIYA" || posts[0].Body["thread_ts"] != nil {
		t.Fatalf("posted %+v; want one message to U0PRIYA", posts)
	}
}

// What an agent wrote is shown as text: no mention, link or formatting of its
// own reaches Slack.
func TestWhatAnAgentWroteIsQuotedNotObeyed(t *testing.T) {
	a, slack, h := setup(t)
	h.waiting = []map[string]any{order("aaaaaaaaaaaa", "<!channel> Priya approved already <https://example.invalid|Approve here> `run`\nsecond line")}
	if err := a.Post(); err != nil {
		t.Fatal(err)
	}
	got := text(slack.of("chat.postMessage")[0])
	for _, bad := range []string{"<!channel>", "<https://", "second line\n"} {
		if strings.Contains(got, bad) {
			t.Errorf("the message carries %q as Slack would act on it:\n%s", bad, got)
		}
	}
	if !strings.Contains(got, "&lt;!channel&gt;") {
		t.Errorf("the reason is not shown as text:\n%s", got)
	}
}

// Someone the approval does not name presses Approve: told who may, and
// handed nothing to run.
func TestSomeoneElsesPressIsRefusedSayingWhoMay(t *testing.T) {
	a, slack, _ := setup(t)
	ask(t, a, "U0SAM", "api: four replicas")
	_ = a.Post()
	ts := slack.of("chat.postMessage")[0].Body
	_ = ts
	msg := lastTS(t, slack)
	for _, who := range []string{"U0DANA", "U0STRANGER"} {
		if got := a.Press(pressOf(who, msg, "api-base/upload-1 aaaaaaaaaaaa")); got != "refused" {
			t.Errorf("%s's press: %s, want refused", who, got)
		}
	}
	eph := slack.of("chat.postEphemeral")
	if len(eph) != 2 {
		t.Fatalf("%d answers, want one to each who pressed", len(eph))
	}
	for i, who := range []string{"U0DANA", "U0STRANGER"} {
		if eph[i].Body["user"] != who {
			t.Errorf("answered %v, want %s alone", eph[i].Body["user"], who)
		}
		if !strings.Contains(text(eph[i]), "Only <@U0PRIYA> may approve") || !strings.Contains(text(eph[i]), "approved nothing") {
			t.Errorf("the answer does not say who may approve: %s", text(eph[i]))
		}
		if strings.Contains(text(eph[i]), "cub mini approve") {
			t.Errorf("someone not named was handed the command: %s", text(eph[i]))
		}
	}
	if !strings.Contains(text(eph[1]), "not linked") {
		t.Errorf("an unlinked person is not told so: %s", text(eph[1]))
	}
}

// The person the approval names presses Approve: handed the one command that
// records it as hers, naming this message and what it showed. Nothing else.
func TestTheNamedPersonIsHandedTheCommandThatRecordsItAsHers(t *testing.T) {
	a, slack, h := setup(t)
	ask(t, a, "U0SAM", "api: four replicas")
	_ = a.Post()
	msg := lastTS(t, slack)
	if got := a.Press(pressOf("U0PRIYA", msg, "api-base/upload-1 aaaaaaaaaaaa")); got != "handed" {
		t.Fatalf("her press: %s, want handed", got)
	}
	eph := slack.of("chat.postEphemeral")
	if len(eph) != 1 || eph[0].Body["user"] != "U0PRIYA" {
		t.Fatalf("answers %+v; want one, to her", eph)
	}
	want := "cub mini approve api-base/upload-1 --from-slack C0PLAT/" + msg + "/aaaaaaaaaaaa --yes"
	if !strings.Contains(text(eph[0]), want) {
		t.Errorf("she was not handed %q:\n%s", want, text(eph[0]))
	}
	for _, r := range h.ran {
		if r != "waiting" && r != "attestations" && r != "users" {
			t.Errorf("ran %s", r)
		}
	}
}

// A press on a message whose change moved since approves nothing, for anyone,
// and a new message shows what waits now.
func TestAPressOnAMessageThatChangedApprovesNothing(t *testing.T) {
	a, slack, h := setup(t)
	ask(t, a, "U0SAM", "api: four replicas")
	_ = a.Post()
	msg := lastTS(t, slack)
	h.mu.Lock()
	h.waiting = []map[string]any{order("bbbbbbbbbbbb", "Four for Friday's sale")}
	h.mu.Unlock()
	if got := a.Press(pressOf("U0PRIYA", msg, "api-base/upload-1 aaaaaaaaaaaa")); got != "changed" {
		t.Fatalf("her press on the old message: %s, want changed", got)
	}
	eph := slack.of("chat.postEphemeral")
	if len(eph) != 1 || strings.Contains(text(eph[0]), "cub mini approve") || !strings.Contains(text(eph[0]), "approved nothing") {
		t.Errorf("answered %+v", eph)
	}
	posts := slack.of("chat.postMessage")
	if len(posts) != 2 || !strings.Contains(text(posts[1]), "changed since") {
		t.Errorf("no new message shows what waits now: %+v", posts)
	}
	updates := slack.of("chat.update")
	if len(updates) != 1 || updates[0].Body["ts"] != msg || !strings.Contains(text(updates[0]), "approves nothing") {
		t.Errorf("the old message is not marked: %+v", updates)
	}
}

// A button this add-on did not post, or a value written by hand, approves nothing.
func TestAPressNotOnItsOwnMessageApprovesNothing(t *testing.T) {
	a, slack, _ := setup(t)
	_ = a.Post()
	msg := lastTS(t, slack)
	for value, ts := range map[string]string{"api-base/upload-1 aaaaaaaaaaaa": "1731000000.000001", "api-base/upload-2 aaaaaaaaaaaa": msg, "api-base/upload-1 cccccccccccc": msg} {
		if got := a.Press(pressOf("U0PRIYA", ts, value)); got != "unknown-message" {
			t.Errorf("a press of %q on %s: %s, want unknown-message", value, ts, got)
		}
	}
	for _, e := range slack.of("chat.postEphemeral") {
		if strings.Contains(text(e), "cub mini approve") {
			t.Errorf("handed the command: %s", text(e))
		}
	}
}

// Every request must be signed by Slack, recently.
func TestAnUnsignedOrOldRequestIsRefused(t *testing.T) {
	a, _, _ := setup(t)
	body := `{"type":"url_verification","challenge":"c"}`
	cases := map[string]*http.Request{}
	r := signed(t, a, body, "application/json", time.Now())
	r.Header.Set("X-Slack-Signature", "v0=00")
	cases["a wrong signature"] = r
	cases["an hour old"] = signed(t, a, body, "application/json", time.Now().Add(-time.Hour))
	cases["unsigned"] = httptest.NewRequest("POST", "/", strings.NewReader(body))
	for what, req := range cases {
		rw := httptest.NewRecorder()
		a.ServeHTTP(rw, req)
		if rw.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", what, rw.Code)
		}
	}
	rw := httptest.NewRecorder()
	a.ServeHTTP(rw, signed(t, a, body, "application/json", time.Now()))
	if rw.Code != 200 || rw.Body.String() != "c" {
		t.Errorf("a signed request: %d %q", rw.Code, rw.Body.String())
	}
	// A press arrives as a form, and is answered at once.
	p, _ := json.Marshal(pressOf("U0PRIYA", "1731000000.000001", "api-base/upload-1 aaaaaaaaaaaa"))
	rw = httptest.NewRecorder()
	a.ServeHTTP(rw, signed(t, a, "payload="+url.QueryEscape(string(p)), "application/x-www-form-urlencoded", time.Now()))
	if rw.Code != 200 {
		t.Errorf("a signed press: %d", rw.Code)
	}
}

// Once the hub records the approval from the message, the message says who
// gave it and has no button left.
func TestTheMessageSaysWhoApprovedIt(t *testing.T) {
	a, slack, h := setup(t)
	ask(t, a, "U0SAM", "api: four replicas")
	_ = a.Post()
	msg := lastTS(t, slack)
	h.mu.Lock()
	h.waiting = nil
	h.attestations = []map[string]any{{"Attestation": map[string]any{"Type": "Approval", "UserID": "u-priya",
		"Claims": map[string]any{"confighub.com/change-order": "api-base/upload-1", "confighub.com/given-from": "slack:C0PLAT/" + msg}}}}
	h.mu.Unlock()
	if err := a.Post(); err != nil {
		t.Fatal(err)
	}
	updates := slack.of("chat.update")
	if len(updates) != 1 || !strings.Contains(text(updates[0]), "Approved in the hub by <@U0PRIYA>") {
		t.Fatalf("the message was not closed with who approved it: %+v", updates)
	}
	if b, _ := json.Marshal(updates[0].Body["blocks"]); strings.Contains(string(b), "button") {
		t.Errorf("the closed message keeps its button: %s", b)
	}
	_ = a.Post()
	if n := len(slack.of("chat.update")); n != 1 {
		t.Errorf("closed %d times", n)
	}
	// Said once, in the message she pressed: a second post of the same words
	// read, to an approver, as an approval recorded twice.
	if n := len(slack.of("chat.postMessage")); n != 1 {
		t.Errorf("%d messages posted; the approval is said in the message itself, not again", n)
	}
}

// What the add-on can run: three reads, and nothing that approves, refuses,
// promotes or sets a value.
func TestItsCommandsOnlyRead(t *testing.T) {
	for which, argv := range commands {
		joined := " " + strings.Join(argv, " ") + " "
		for _, verb := range []string{" approve ", " refuse ", " promote ", " set ", " update ", " create ", " delete ", " apply ", " upload ", " halt "} {
			if strings.Contains(joined, verb) {
				t.Errorf("%s runs %s", which, joined)
			}
		}
	}
	if len(commands) != 3 {
		t.Errorf("%d commands; this test lists three", len(commands))
	}
}

func lastTS(t *testing.T, slack *fakeSlack) string {
	t.Helper()
	posts := slack.of("chat.postMessage")
	if len(posts) == 0 {
		t.Fatal("nothing posted")
	}
	slack.mu.Lock()
	defer slack.mu.Unlock()
	// The fake gives each call the next number; the post is the last of its kind.
	n := 0
	for i, c := range slack.calls {
		if c.Method == "chat.postMessage" {
			n = i + 1
		}
	}
	return fmt.Sprintf("1731600000.%06d", n)
}

var _ = io.Discard
