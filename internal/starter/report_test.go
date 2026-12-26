package starter

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// reportWorlds are app folders the shipped starters and a job starter are
// tried on: one each fits, two fit with one chosen, and none fits.
func reportWorlds(t *testing.T) (ms []*Manifest, worlds map[string]Inputs) {
	job, err := Parse("job.yaml", []byte("starter: nightly-job\nversion: 1\nabout: A scheduled job.\nlooks_for:\n  files: [crontab, app.env]\nowns: [JOB_]\ndefaults:\n  - key: JOB_RETRIES\n    value: \"2\"\n    reason: Twice more.\nwires:\n  approval: live\n"))
	if err != nil {
		t.Fatal(err)
	}
	ms = append(shipped(t), job)
	vercelRoot := write(t, map[string]string{".vercel-contract-stand-in": "x\n"})
	worlds = map[string]Inputs{
		"a web service":           {Dir: write(t, map[string]string{".env": "PORT=3000\n"})},
		"a job, which web fits":   {Dir: write(t, map[string]string{"crontab": "0 2 * * * run\n", "app.env": "A=1\n"})},
		"a Vercel app, with .env": {Dir: write(t, map[string]string{".env": "A=1\n", ".env.production": "A=1\n", ".vercel/project.json": `{"projectId":"p","orgId":"o"}`}), ProviderRoot: vercelRoot},
		"nothing a starter knows": {Dir: write(t, map[string]string{"README.md": "x\n"})},
	}
	return ms, worlds
}

// reportDisagreements compares, in each world, what the condition report
// says was used with what Make chose, and every starter's fit with what
// detection found.
func reportDisagreements(t *testing.T) []string {
	ms, worlds := reportWorlds(t)
	var bad []string
	for name, in := range worlds {
		matches := Detect(ms, in)
		p, err := Make(matches, nil)
		var chosen *Manifest
		if err == nil && p != nil {
			chosen = p.Starter
		}
		used := ""
		for i, c := range Consider(matches, chosen) {
			if c.Fits != matches[i].Matched {
				bad = append(bad, name+": the report says "+c.Starter+" fits differently from detection")
			}
			if c.Chosen {
				used = c.Starter
			}
			if !c.Fits && c.Why == "" {
				bad = append(bad, name+": the report gives no reason "+c.Starter+" did not fit")
			}
		}
		want := ""
		if chosen != nil {
			want = chosen.Starter
		}
		if used != want {
			bad = append(bad, name+": the report says "+used+" is used, and adopt uses "+want)
		}
	}
	return bad
}

// TestTheConditionReportSaysWhatAdoptDoes: in each world the report names
// the starter Make chooses, says every starter's fit as detection found it,
// and gives a reason for each that did not fit. With the report planted to
// differ from the choice, the comparison fails.
func TestTheConditionReportSaysWhatAdoptDoes(t *testing.T) {
	if bad := reportDisagreements(t); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "\n"))
	}
	var after []string
	plant("report-differs", func() { after = reportDisagreements(t) })
	if len(after) == 0 {
		t.Fatal("with the report planted to differ from the choice, the comparison still agrees")
	}
	ms, worlds := reportWorlds(t)
	matches := Detect(ms, worlds["a job, which web fits"])
	p, _ := Make(matches, nil)
	var b bytes.Buffer
	WriteConsidered(&b, Consider(matches, p.Starter))
	got := b.String()
	for _, want := range []string{
		"  nightly-job, version 1: fits, and is the one used: crontab is there; app.env is there.",
		"  web, version 1: fits, but is not used: nightly-job names every file it needs, and web fits by one of a list.",
		"  vercel, version 1: does not fit: none of .env.production, .env.local, vercel.json.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	record(t, "condition_report", map[string]any{"report": strings.Split(strings.TrimSpace(got), "\n"), "planted_report_differs": after})
}

// TestTheKeyReferenceNamesEveryKeyTheStarterOwns: every default with its
// reason and copies, and every described key with its line.
func TestTheKeyReferenceNamesEveryKeyTheStarterOwns(t *testing.T) {
	m, err := Parse("job.yaml", []byte("starter: nightly-job\nversion: 1\nabout: A scheduled job.\nlooks_for:\n  files: [crontab, app.env]\nowns: [JOB_, CRON_SCHEDULE]\ndefaults:\n  - key: JOB_RETRIES\n    value: \"2\"\n    reason: Twice more.\n  - key: JOB_FLAGS\n    value: mode=strict\n    reason: Runs check their input.\ndescribes:\n  - key: CRON_SCHEDULE\n    description: When the job runs; each job has its own, so there is no default.\nwires:\n  approval: live\n"))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	WriteReference(&b, m.Starter, m.Owns, m.Reference())
	want := "Keys nightly-job owns (JOB_, CRON_SCHEDULE):\n" +
		"  JOB_RETRIES=2, in every copy: base, staging and live, from pattern-nightly-job/nightly-job-service: Twice more.\n" +
		"  JOB_FLAGS=mode=strict, in every copy: base, staging and live, from pattern-nightly-job/nightly-job-service: Runs check their input.\n" +
		"  CRON_SCHEDULE, no default, in none: no default; a person sets it in the copy that needs it: When the job runs; each job has its own, so there is no default.\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
	annotations := map[string]any{}
	for _, a := range KeyAnnotations(m) {
		k, v, _ := strings.Cut(a, "=")
		if strings.Contains(v, "=") || len(v) > 1024 {
			t.Fatalf("cub would refuse the annotation %s: %s", k, v)
		}
		annotations[k] = strings.ReplaceAll(v, `\u003d`, "=")
	}
	owns, refs := ParseKeys(annotations, m.Starter, false)
	if strings.Join(owns, ",") != "JOB_,CRON_SCHEDULE" || len(refs) != 3 || refs[0] != m.Reference()[0] || refs[1] != m.Reference()[1] || refs[2] != m.Reference()[2] {
		t.Fatalf("read back %v %+v", owns, refs)
	}
	// A reason longer than an annotation holds is shortened, not refused.
	long := *m
	long.Defaults = []Default{{Key: "JOB_RETRIES", Value: "2", Reason: strings.Repeat("A long reason. ", 200)}}
	for _, a := range KeyAnnotations(&long) {
		if len(a) > 1100 {
			t.Fatalf("an annotation of %d characters", len(a))
		}
	}
	var unbounded int
	plant("annotation-unbounded", func() { unbounded = len(KeyAnnotations(&long)[1]) })
	if unbounded <= 1100 {
		t.Fatal("with the limit planted out, the long reason still fits")
	}
	for _, s := range shipped(t) {
		if len(s.Reference()) != len(s.Defaults)+len(s.Describes) {
			t.Errorf("%s: the reference misses a key", s.Starter)
		}
	}
	record(t, "key_reference", strings.Split(strings.TrimSpace(b.String()), "\n"))
}

// TestWhatWasConsideredIsReadBackAsWritten, within an annotation's limit,
// however long the reasons.
func TestWhatWasConsideredIsReadBackAsWritten(t *testing.T) {
	cs := []Considered{{"web", 1, true, true, ".env is there"}, {"vercel", 1, false, false, "no .env.production"}}
	got := ParseConsidered(ConsideredValue(cs))
	if len(got) != 2 || got[0] != cs[0] || got[1] != cs[1] {
		t.Fatalf("read back %+v", got)
	}
	var many []Considered
	for i := 0; i < 12; i++ {
		many = append(many, Considered{fmt.Sprintf("starter-%d", i), 1, false, false, strings.Repeat("a long reason ", 30)})
	}
	if v := ConsideredValue(many); len(v) > 1000 || len(ParseConsidered(v)) != 12 {
		t.Fatalf("%d characters, %d read back", len(v), len(ParseConsidered(v)))
	}
}

// With many starters considered, the line saying why the chosen one fits is
// kept whole, and the others' reasons are shortened instead.
func TestConsideredKeepsTheChosenStartersReasonWhole(t *testing.T) {
	for _, fault := range []string{"", "chosen-shortened-first"} {
		t.Run("planted="+fault, func(t *testing.T) {
			why := strings.Repeat("a reason that is long enough to matter ", 6)
			var cs []Considered
			for i := 0; i < 16; i++ {
				cs = append(cs, Considered{Starter: fmt.Sprintf("s%02d", i), Version: 1, Why: why})
			}
			cs = append(cs, Considered{Starter: "chosen", Version: 1, Fits: true, Chosen: true, Why: "fits, and is the one used: " + why})
			var v string
			if fault != "" {
				plant(fault, func() { v = ConsideredValue(cs) })
			} else {
				v = ConsideredValue(cs)
			}
			if len(v) > annotationLimit {
				t.Fatalf("the value is %d characters, over the limit", len(v))
			}
			var kept string
			for _, c := range ParseConsidered(v) {
				if c.Chosen {
					kept = c.Why
				}
			}
			whole := kept == "fits, and is the one used: "+why
			if fault == "" && !whole {
				t.Errorf("the chosen starter's reason was shortened: %q", kept)
			}
			if fault != "" && whole {
				t.Errorf("with %s planted the chosen starter's reason stayed whole", fault)
			}
		})
	}
}
