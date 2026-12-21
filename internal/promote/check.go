package promote

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// checkType is the Attestation Type of a release check, which
// require-approval --after-check makes live's stage wait for.
const checkType = "ReleaseCheck"

// checkClaim marks a check this command recorded, so that a later passing one
// withdraws only its own earlier failures, never a rejection a person recorded.
const checkClaim = "confighub.com/check=cub-mini"

// Check is "cub mini check APP --change-order BASE/ORDER --url URL" or "--run
// CMD": a copy already running the change, such as staging, is checked, and the
// result is recorded as a ReleaseCheck attestation of the change order's
// revisions, a pass or a rejection. Where live's stage waits for one
// (require-approval --after-check), a rejection stops live until a check passes.
func Check(cub string, args []string) error {
	flags := words.NewFlags("check")
	order := flags.String("change-order", "", "the change order the copy runs, as BASE/NAME (required)")
	url := flags.String("url", "", "check the copy by GET URL: it passes when it answers 2xx")
	expect := flags.String("expect", "", "with --url, it passes only when the answer holds this text")
	run := flags.String("run", "", "check the copy by running CMD in a shell: it passes when it exits 0")
	on := flags.String("on", "staging", "the copy that was checked, as recorded with the result")
	var pos []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		pos, rest = append(pos, rest[0]), rest[1:]
	}
	if len(pos) != 1 || *order == "" || (*url == "") == (*run == "") {
		return fmt.Errorf("say the app, the change order and how to check it: cub mini check APP --change-order BASE/NAME --url URL, or --run CMD")
	}
	app := pos[0]
	base, name, ok := strings.Cut(*order, "/")
	if !ok || base != app+"-base" {
		return fmt.Errorf("the change order is named as %s-base/NAME", app)
	}
	config, ctx := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || ctx == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: ctx}
	if _, err := c.Run("changeorder", "get", "--space", base, name); err != nil {
		return fmt.Errorf("there is no change order %s: %v", *order, hubError(err))
	}
	passed, what := checkURL(*url, *expect), "GET "+*url
	if *run != "" {
		passed, what = checkCommand(*run), *run
	}
	result := "failed"
	if passed.ok {
		result = "passed"
	}
	note := fmt.Sprintf("%s on %s-%s %s: %s", what, app, *on, result, passed.detail)
	create := []string{"attestation", "create", "--space", base, "--type", checkType, "--change-order", *order, "--note", note,
		"--claim", checkClaim, "--claim", "confighub.com/checked-copy=" + app + "-" + *on}
	if *url != "" {
		create = append(create, "--claim", "confighub.com/check-url="+*url)
	}
	if !passed.ok {
		create = append(create, "--reject")
	}
	if _, err := c.Run(create...); err != nil {
		return fmt.Errorf("the check %s, but could not be recorded: %v", result, hubError(err))
	}
	fmt.Printf("The check %s: %s.\n", result, note)
	if !passed.ok {
		fmt.Printf("  Recorded as a rejection of %s. Where %s-live waits for a check, it takes nothing of this change order until a check passes.\n", *order, app)
		return fmt.Errorf("the check failed")
	}
	// A pass withdraws this command's own earlier failures of the change order;
	// a rejection anyone recorded otherwise stands.
	withdrawn := 0
	if found, err := rows(c, "attestation", "list", "--space", base); err == nil {
		co := changeOrderID(c, base, name)
		for _, r := range found {
			a := unwrapped(r, "Attestation")
			if cubclient.String(a, "Type") != checkType || cubclient.String(a, "Result") != "Fail" || cubclient.String(a, "RevokedAt") != "" ||
				cubclient.String(a, "ChangeOrderID") != co || !ownCheck(a) {
				continue
			}
			if _, err := c.Run("attestation", "revoke", cubclient.String(a, "AttestationID"), "--note", "a later check passed: "+note); err == nil {
				withdrawn++
			}
		}
	}
	if withdrawn > 0 {
		fmt.Printf("  %s withdrawn, with why: a later check passed.\n", words.Count(withdrawn, "earlier failed check"))
	}
	fmt.Printf("  Recorded as a pass of %s. Once approved, %s-live takes it: cub mini promote %s-live --change-order %s\n", *order, app, app, *order)
	return nil
}

type checkResult struct {
	ok     bool
	detail string
}

func checkURL(url, expect string) checkResult {
	if url == "" {
		return checkResult{}
	}
	cx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cx, http.MethodGet, url, nil)
	if err != nil {
		return checkResult{false, err.Error()}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return checkResult{false, "no answer: " + firstLine(err.Error())}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return checkResult{false, resp.Status}
	}
	if expect != "" && !strings.Contains(string(body), expect) {
		return checkResult{false, fmt.Sprintf("%s, without %q", resp.Status, expect)}
	}
	return checkResult{true, resp.Status}
}

func checkCommand(cmd string) checkResult {
	cx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(cx, "sh", "-c", cmd).CombinedOutput()
	if err != nil {
		last := strings.TrimSpace(string(out))
		if i := strings.LastIndex(last, "\n"); i >= 0 {
			last = last[i+1:]
		}
		return checkResult{false, strings.TrimSpace(firstLine(err.Error()) + " " + last)}
	}
	return checkResult{true, "exit 0"}
}

func ownCheck(a map[string]any) bool {
	claims, _ := a["Claims"].(map[string]any)
	k, v, _ := strings.Cut(checkClaim, "=")
	s, _ := claims[k].(string)
	return s == v
}

func changeOrderID(c cubclient.Client, space, name string) string {
	if o, err := c.Object("ChangeOrder", "changeorder", "get", "--space", space, name); err == nil {
		return cubclient.String(o, "ChangeOrderID")
	}
	return ""
}
