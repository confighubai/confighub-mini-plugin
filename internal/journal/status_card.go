package journal

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"strings"
)

// StatusCard prints a compact, cub-scout-style ASCII card summarizing
// ConfigHub's local record, environment mode, and human-gate state for a folder.
// With --guide, it prints a repo-aware capabilities menu tailored to the
// files in the folder (backing /confighub:help).
func StatusCard(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("card")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	space := flags.String("space", "", "scope status card to a named ConfigHub Space (defaults to CONFIGHUB_SPACE if set)")
	guide := flags.Bool("guide", false, "print a repo-aware capabilities menu of what ConfigHub can do here")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	restoreSpace, err := WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := Project(cwd)
	color := card.UseColor(w)

	var changeCount int
	files := RecordHistory(project)
	for _, f := range files {
		for _, st := range f.Steps {
			changeCount += len(st.Values)
		}
	}

	appName := AdoptedName(project)
	folderName := filepath.Base(project)
	if folderName == "" || folderName == "." || folderName == "/" {
		folderName = "project"
	}

	if *guide {
		renderGuideCard(w, project, folderName, appName, changeCount, color)
		return nil
	}

	memoryLine := fmt.Sprintf("memory       %s %s (~/.confighub)", card.Green("✓", color), words.Count(changeCount, "recorded setting change"))
	if changeCount == 0 {
		memoryLine = fmt.Sprintf("memory       %s no setting edits recorded here yet", card.Dim("·", color))
	}

	locks := ListLocks(project)
	var locksLine string
	if len(locks) > 0 {
		var parts []string
		for i, fl := range locks {
			if i >= 4 {
				parts = append(parts, fmt.Sprintf("+%d more", len(locks)-4))
				break
			}
			if fl.Reason != "" {
				parts = append(parts, fmt.Sprintf("%s (%s)", fl.Key, fl.Reason))
			} else {
				parts = append(parts, fl.Key)
			}
		}
		locksLine = fmt.Sprintf("locks        %s %s: %s", card.Yellow("🔒", color), words.Count(len(locks), "active local lock"), strings.Join(parts, ", "))
	}

	statusLine := hooksStatusLine(color)
	spaceName := ActiveSpace()
	var spaceLine, configFilesLine string
	if spaceName != "" {
		spaceLine = fmt.Sprintf("space        %s %s (durable local Space · promote via 'cub agent push --apply-guards')", card.Green("✓", color), spaceName)
		if localFiles := LocalConfigFiles(project); len(localFiles) > 0 {
			shown := localFiles
			if len(shown) > 5 {
				shown = append(append([]string(nil), localFiles[:5]...), fmt.Sprintf("+%d more", len(localFiles)-5))
			}
			configFilesLine = fmt.Sprintf("config files %s %s (durable in Space %s)", card.Dim("·", color), strings.Join(shown, ", "), spaceName)
		}
	}

	if appName == "" {
		lines := []string{
			card.Branch(false) + statusLine,
		}
		if spaceLine != "" {
			lines = append(lines, card.Branch(false)+spaceLine)
		}
		if configFilesLine != "" {
			lines = append(lines, card.Branch(false)+configFilesLine)
		}
		lines = append(lines, card.Branch(false)+memoryLine)
		if locksLine != "" {
			lines = append(lines, card.Branch(false)+locksLine)
		}
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("environments %s plugin only (run /confighub:staging to add staging + prod)", card.Dim("·", color)),
			card.Branch(true)+fmt.Sprintf("waiting      %s nothing waiting for your approval", card.Green("✓", color)),
		)
		title := "ConfigHub · " + folderName + " (plugin only · offline)"
		if spaceName != "" {
			title = "ConfigHub · Space " + spaceName + " (" + folderName + " · local)"
		}
		card.Render(w, title, lines, "/confighub:help · /confighub:why <KEY> · /confighub:changes · /confighub:staging", color)
		return nil
	}

	cfgPath, ctxName := RegisteredAgentSession(project)
	// If the folder still has .confighub-app but its registered local hub was
	// removed (e.g. after cub mini uninstall --delete-data), report accurately
	// instead of claiming staging/production are active.
	if cfgPath != "" {
		if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
			lines := []string{
				card.Branch(false) + statusLine,
				card.Branch(false) + memoryLine,
			}
			if locksLine != "" {
				lines = append(lines, card.Branch(false)+locksLine)
			}
			lines = append(lines,
				card.Branch(false)+fmt.Sprintf("environments %s local hub removed (stale .confighub-app for %s)", card.Dim("·", color), appName),
				card.Branch(true)+fmt.Sprintf("cleanup      %s remove .confighub-app or run /confighub:staging to reconnect", card.Dim("·", color)),
			)
			card.Render(w, "ConfigHub · "+folderName+" (hub removed · plugin only)", lines, "/confighub:help · /confighub:changes · /confighub:staging", color)
			return nil
		}
	}

	// StatusCard runs locally without making network requests, so never claim
	// remote staging/production readiness or live Hub connectivity without a
	// remote check.
	lines := []string{
		card.Branch(false) + statusLine,
		card.Branch(false) + memoryLine,
	}
	if locksLine != "" {
		lines = append(lines, card.Branch(false)+locksLine)
	}
	if cfgPath != "" {
		hubLabel := "registered local session"
		if ctxName != "" {
			hubLabel = fmt.Sprintf("registered session %q", ctxName)
		}
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("hub          %s %s (remote status not queried by offline card)", card.Dim("·", color), hubLabel),
			card.Branch(true)+fmt.Sprintf("verify       %s run cub mini waiting to check live staging/prod state (approve via cub variant approve --change-order)", card.Dim("·", color)),
		)
		card.Render(w, "ConfigHub · "+appName+" (hub configured · remote unverified)", lines, "/confighub:help · cub mini waiting · cub variant approve --change-order", color)
		return nil
	}
	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("hub          %s .confighub-app names %q, but no hub connection is verified locally", card.Dim("·", color), appName),
		card.Branch(true)+fmt.Sprintf("verify       %s run cub mini waiting or /confighub:staging to verify staging/prod (approve via cub variant approve --change-order)", card.Dim("·", color)),
	)
	card.Render(w, "ConfigHub · "+appName+" (app marker only · hub unverified)", lines, "/confighub:help · cub mini waiting · /confighub:staging", color)
	return nil
}

func hooksStatusLine(color bool) string {
	if haltFileExists() {
		return fmt.Sprintf("status       %s (~/.confighub/halt active)", card.BadgeHalted(color))
	}
	clients := WiredClients()
	if len(clients) > 0 {
		return fmt.Sprintf("status       %s (%s)", card.BadgeOn(color), strings.Join(clients, ", "))
	}
	if strings.TrimSpace(os.Getenv("CONFIGHUB_SESSION_ID")) != "" {
		return fmt.Sprintf("status       %s (session-scoped hooks)", card.BadgeOn(color))
	}
	return fmt.Sprintf("status       %s (run 'cub agent setup' or launch via 'cub agent claude')", card.BadgeOff(color))
}

func renderGuideCard(w io.Writer, project, folderName, appName string, changeCount int, color bool) {
	has := func(rel string) bool {
		_, err := os.Stat(filepath.Join(project, rel))
		return err == nil
	}
	var detected []string
	if has(".env") || has(".env.local") || has("app-config.json") {
		detected = append(detected, "app config (.env / JSON)")
	}
	if has("vercel.json") {
		detected = append(detected, "Vercel")
	}
	if has("fly.toml") {
		detected = append(detected, "Fly.io")
	}
	hasK8s := has("kustomization.yaml") || has("Chart.yaml") || has("k8s") || has("charts")
	if hasK8s {
		detected = append(detected, "Kubernetes / GitOps")
	}
	hasBundle := has(".confighub-bundle.yaml")
	if hasBundle {
		detected = append(detected, "OCI Config Bundle")
	}

	status := "plugin only · offline (zero servers, no account)"
	if appName != "" {
		status = "app marker " + appName + " (hub status unverified locally; run cub mini waiting)"
	}

	header := "ConfigHub · What you can do in " + folderName
	lines := []string{
		card.Branch(false) + fmt.Sprintf("%s  %s (%s)", card.Bold("Status", color), status, words.Count(changeCount, "recorded edit")),
	}
	if len(detected) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("%s  %s", card.Bold("Detected", color), strings.Join(detected, " · ")))
	}

	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("%s  Ask \"Why is <KEY> set?\" · /confighub:changes · /confighub:why <KEY>", card.Bold("1. Memory", color)),
		card.SubBranch(false, true)+card.Dim("Guardrails: cub agent lock <KEY> --reason \"...\" · cub agent undo --dry-run · cub agent checks", color),
	)

	if appName == "" {
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("%s  Ask \"Try <KEY>=<VAL> in a preview\" or run /confighub:staging", card.Bold("2. Previews & prod gates", color)),
			card.SubBranch(false, true)+card.Dim("Sandboxes: cub env exec --mode test --capture -- <CMD> (blocks sk_live_* before boot)", color),
		)
	} else {
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("%s  Ask \"Open Friday's prod settings as a preview\" · cub changeorder list", card.Bold("2. Previews & prod gates", color)),
			card.SubBranch(false, true)+card.Dim("Deliver & drift: cub repo deliver --compare --card · cub env exec --mode test --capture", color),
		)
	}

	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("%s  cub agent changes --export-md diff.md · cub repo starter-export --out starter.yaml", card.Bold("3. Share what worked", color)),
		card.SubBranch(false, true)+card.Dim("Team handoff: cub env share/join (memory-only, no .env in Slack) · /confighub:to-hub", color),
	)

	ociHint := "cub bundle init|validate|build|podspec (K8s 1.36+ volumes[].image, >1 MiB OK)"
	if hasBundle {
		ociHint = "cub bundle validate · cub bundle build --out dist/bundle.oci (PostToolUse active)"
	} else if hasK8s {
		ociHint = "/confighub:inventory (read-only GitOps map) · " + ociHint
	}
	lines = append(lines,
		card.Branch(true)+fmt.Sprintf("%s  %s", card.Bold("4. K8s & OCI bundles", color), ociHint),
		card.SubBranch(true, true)+card.Dim("Interactive storyboards & guide: https://confighub.github.io/helm-expt/ai-agents/storyboards.html", color),
	)

	card.Render(w, header, lines, "Just ask Claude in plain English — or run /confighub:changes · /confighub:staging · /confighub:inventory", color)
}
