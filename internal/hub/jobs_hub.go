package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// The package's side of /confighub:staging and /confighub:start-from: only
// the package's program reaches it, through cub mini app-job, so the plugin's
// program links none of it.

var appNameRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)

// legacyOwnerHub is wired only by Mini so confighub-plugin never links the
// retired embedded server launcher.
var legacyOwnerHub func(pkg, owner string, use bool) (string, bool, error)

// ensureHubForJob returns an already-reachable cub context if one is active,
// or starts a Local Hub via official confighub/cub-server ("cub server local up")
// without ever hitting the retired confighub-mini tarball releases API.
func ensureHubForJob(owner, job string, out io.Writer) (context string, current bool, created bool, err error) {
	cubBin := findCubBinary(owner)
	if cubBin == "" {
		cubBin, err = ensureOpenSourceTools(owner, true, false, out)
		if err != nil {
			return "", false, false, err
		}
	}
	if ctxName, server, herr := hubForRecord(cubBin, owner, os.Getenv("CUB_CONTEXT")); herr == nil && ctxName != "" && server != "" {
		c := cubclient.Client{Cub: cubBin, Config: owner, Context: ctxName}
		if _, pingErr := c.Run("space", "list", "-o", "json"); pingErr == nil {
			cur := currentContextIn(cubBin, owner)
			return ctxName, cur == "" || cur == ctxName, false, nil
		}
	}
	_, ctxName, err := localHub(owner, job, out)
	if err != nil {
		return "", false, false, err
	}
	cur := currentContextIn(cubBin, owner)
	return ctxName, cur == "" || cur == ctxName, true, nil
}

// appJobSteps are the steps that need a hub. A test replaces them.
var appJobSteps = struct {
	// hub starts the owner's hub when it is not running and returns its
	// context, and whether that is cub's current context.
	hub func(pkg, owner string) (context string, current bool, created bool, err error)
	// apps lists the apps in the hub.
	apps func(c cubclient.Client) ([]string, error)
	// connect makes the folder an app, as arrival does, and returns what
	// adopt said and whether production holds starting values.
	connect func(pkg, owner, context, project, name, role, own string, adoptArgs []string) (said string, starting bool, err error)
	// waiting is what waits for the person in the app this folder holds.
	waiting func(cub, project string) (string, error)
	// copyRecord copies the folder's record into the hub.
	copyRecord func(cub, project string) (string, error)
	// readHost reads, and only reads, the settings of the host the folder
	// is linked to, or of the Heroku app the person named.
	readHost func(project, heroku, unikraft string) (*promote.HostStart, error)
	// keepHeroku keeps the Heroku apps production and staging run as, for
	// approving to send production's settings there once the person says
	// yes, and for staging's changes to say where they would go; named is
	// an app the person named with --heroku.
	keepHeroku func(cub, app, project, production, staging string, named bool) error
	// keepUnikraft keeps the Unikraft Cloud service the person named.
	keepUnikraft func(cub, app, project, service, metro string) error
}{
	readHost:     promote.ReadHostStartFor,
	keepHeroku:   promote.RememberHerokuApp,
	keepUnikraft: promote.RememberUnikraftService,
	hub: func(pkg, owner string) (string, bool, bool, error) {
		if pkg != "" && exists(filepath.Join(pkg, "manifest.json")) && legacyOwnerHub != nil {
			QuietRuntime = true
			use := newConfiguration(pkg)
			context, created, err := legacyOwnerHub(pkg, owner, use)
			if err != nil {
				return "", false, false, err
			}
			return context, use || currentContext(pkg, owner) == context, created, nil
		}
		return ensureHubForJob(owner, "staging", os.Stderr)
	},
	apps: hubApps,
	connect: func(pkg, owner, context, project, name, role, own string, adoptArgs []string) (string, bool, error) {
		var said bytes.Buffer
		var starting bool
		err := captureStdout(&said, func() error {
			var e error
			// A session name leaves production's first approval waiting:
			// the person approves it in a terminal of their own.
			starting, e = connectFolder(pkg, owner, context, project, name, role, own, own, adoptArgs, "a slash command", false)
			return e
		})
		return said.String(), starting, err
	},
	waiting: func(cub, project string) (string, error) {
		var said bytes.Buffer
		err := inFolder(project, func() error {
			return captureStdout(&said, func() error { return promote.Waiting(cub, nil) })
		})
		return said.String(), err
	},
	copyRecord: func(cub, project string) (string, error) {
		var said bytes.Buffer
		err := captureStdout(&said, func() error {
			return copyRecord(cub, []string{"--from-record", "--dir", project})
		})
		return said.String(), err
	},
}

// appJobHandedOver is cub mini app-job, which only the plugin's program runs.
func appJobHandedOver(pkg string, input io.Reader, output io.Writer) {
	var answer appJobAnswer
	func() {
		defer func() {
			if v := recover(); v != nil {
				answer.Error = fmt.Sprint(v)
			}
		}()
		require(wholePackage(pkg), "%s is not a whole confighub mini package", pkg)
		var req appJobRequest
		check(json.NewDecoder(input).Decode(&req))
		// What starting a hub, adopting and setting up the agent print is
		// not for the person here; runAppJob says what they now have.
		check(captureStdout(io.Discard, func() error {
			said, err := runAppJob(pkg, req)
			if req.Job == "hub" {
				answer.Context = said
				answer.PreviewAttached = req.Preview != nil && err == nil
			} else {
				answer.Said = said
			}
			return err
		}))
	}()
	check(json.NewEncoder(output).Encode(answer))
}

// One owner operation for a new folder. Older packages ignore Preview and the
// plugin falls back to the individual mini commands. Existing folders use that
// same path to repair an interrupted attachment.
func attachLocalPreview(pkg, cub, project string, preview *requestedPreview, newHub bool) error {
	if !filepath.IsAbs(project) || !appNameRule.MatchString(preview.App) || (len(preview.Settings) > 0) != (strings.TrimSpace(preview.Reason) != "") {
		return fmt.Errorf("invalid preview request")
	}
	if err := validatePreview(project, preview.Settings); err != nil {
		return err
	}
	if !selectedLocalOwner(cub) {
		return fmt.Errorf("the local owner must set up this preview")
	}
	if journal.AdoptedName(project) != "" {
		return fmt.Errorf("this folder already has an attachment")
	}
	return inFolder(project, func() error {
		app := preview.App
		adopt := func() error {
			return promote.AdoptForPreview(cub, project, app, preview.Settings, preview.Reason, newHub)
		}
		agent := app + "-agent"
		var prepared *agentProfiles
		if newHub {
			config := os.Getenv("CUB_CONFIG")
			c := cubclient.Client{Cub: cub, Config: config, Context: os.Getenv("CUB_CONTEXT")}
			// Only an entirely new, unprivileged account may sign in early.
			// A collision stops here, before the app is adopted.
			key := filepath.Join(config, "keys", agent+".jwk")
			account, err := createPreviewAgent(c, agent)
			if err != nil {
				return err
			}
			var profiles agentProfiles
			ready := make(chan error, 1)
			go func() {
				var err error
				profiles, err = preparePreviewProfiles(pkg, c, app, agent, key, account)
				ready <- err
			}()
			if err := errors.Join(adopt(), <-ready); err != nil {
				return err
			}
			prepared = &profiles
		} else if err := adopt(); err != nil {
			return err
		}
		args := []string{app, "--variant", "live"}
		folder, err := findAppFolder(args, project)
		if err != nil {
			return err
		}
		return approvalAgentAfter(pkg, cub, args, agent, folder, nil, false, prepared)
	})
}

// runAppJob does the job and returns what to show the person, in app words:
// staging, production, settings and your agent.
func runAppJob(pkg string, req appJobRequest) (string, error) {
	owner := os.Getenv("CUB_CONFIG")
	if owner == "" {
		return "", fmt.Errorf("CUB_CONFIG must name the person's cub configuration")
	}
	owner, err := filepath.Abs(owner)
	if err != nil {
		return "", err
	}
	cfg, ctx, hadCtx := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT"), os.Getenv("CUB_CONTEXT") != ""
	defer func() {
		os.Setenv("CUB_CONFIG", cfg)
		if hadCtx {
			os.Setenv("CUB_CONTEXT", ctx)
		} else {
			os.Unsetenv("CUB_CONTEXT")
		}
	}()
	os.Setenv("CUB_CONFIG", owner)
	os.Unsetenv("CUB_CONTEXT")
	project := req.Dir
	if req.Job == "hub" {
		if req.Preview != nil {
			if agentKeyIn(owner) != "" {
				return "", fmt.Errorf("the local owner must set up this preview")
			}
			cwd, e := os.Getwd()
			projectDir, dirErr := filepath.EvalSymlinks(project)
			if e != nil || dirErr != nil || realPath(cwd) != projectDir {
				return "", fmt.Errorf("start the preview in its app folder")
			}
		}
		// The selected local hub is returned even when an older plugin
		// requests only startup.
		context, _, created, err := appJobSteps.hub(pkg, owner)
		if err != nil || req.Preview == nil {
			return context, err
		}
		os.Setenv("CUB_CONTEXT", context)
		return context, attachLocalPreview(pkg, packageCub(pkg), project, req.Preview, created)
	}
	cub := packageCub(pkg)
	role, own, hashed := arrivalNames(owner, project)
	listing := req.Job == "start-from" && req.From == ""
	if listing && !exists(filepath.Join(owner, "servers", "mini", "runtime.json")) {
		if _, _, herr := hubForRecord(cub, owner, ctx); herr != nil {
			return noAppsYet + "\n", nil
		}
	}
	// A folder linked to Vercel, Fly or Heroku is read from its host first, before
	// a hub is started: with no settings file, production starts from what
	// the host holds; with one, the files start it, and the host is only
	// compared with them. A link the host does not confirm connects nothing.
	var host *promote.HostStart
	var differ []string
	hostLine := ""
	named := req.Heroku != "" || req.Unikraft != ""
	if req.Job == "staging" && journal.AdoptedName(project) == "" && (linkedToHost(project) || named) {
		read, err := appJobSteps.readHost(project, req.Heroku, req.Unikraft)
		var mismatch promote.LinkMismatch
		switch {
		case err != nil && (!holdsSettingsFile(project) || errors.As(err, &mismatch)):
			return "", err
		case err != nil:
			hostLine = fmt.Sprintf("Your files were connected; the host's production settings could not be read to compare with them (%s).", strings.TrimPrefix(firstLine(err), "nothing was connected: "))
		case read != nil && holdsSettingsFile(project):
			host, differ = read, promote.FilesDiffer(project, read)
		case read != nil:
			host = read
			defer promote.StartFromHost(read)()
		}
	}
	context, current, _, err := appJobSteps.hub(pkg, owner)
	if err != nil {
		return "", err
	}
	os.Setenv("CUB_CONTEXT", context)
	c := cubclient.Client{Cub: cub, Config: owner, Context: context}
	here := journal.AdoptedName(project)
	if listing {
		return appsSaid(c, here, "")
	}
	if here != "" {
		waiting, err := appJobSteps.waiting(cub, project)
		if err != nil {
			waiting = "What waits for you could not be read: " + firstLine(err) + "\n"
		}
		return fmt.Sprintf("This folder is already connected: %s has a staging and a production copy in the hub on this machine.\n%s", here, waiting), nil
	}
	apps, err := appJobSteps.apps(c)
	if err != nil {
		return "", err
	}
	if req.From != "" && !contains(apps, req.From) {
		return appsSaid(c, "", req.From)
	}
	name := strings.ToLower(strings.ReplaceAll(filepath.Base(project), "_", "-"))
	if !appNameRule.MatchString(name) || contains(apps, name) || name == req.From {
		name = hashed
	}
	adoptArgs := []string{project, "--name", name, "--existing-baseline", "--note-outside", "--own-values"}
	if req.From != "" {
		adoptArgs = []string{project, "--name", name, "--pattern", req.From, "--note-outside"}
	}
	adopted, starting, err := appJobSteps.connect(pkg, owner, context, project, name, role, own, adoptArgs)
	if err != nil {
		return "", err
	}
	fromHost := host != nil && !holdsSettingsFile(project)
	if host != nil && host.Host == "Heroku" {
		// An app the person named is kept for approving, as nothing in the
		// folder names it; one the folder's remote names is kept so that a
		// staging change can say where it would go.
		if err := appJobSteps.keepHeroku(cub, name, project, host.App, host.StagingApp, req.Heroku != ""); err != nil && req.Heroku != "" {
			hostLine = fmt.Sprintf("Approving will not send production's settings to %s until you name it once more: %s repo deliver %s --heroku %s (%s).", host.Where, journal.PersonCub(owner), name, host.App, firstLine(err))
		}
	}
	if host != nil && req.Unikraft != "" {
		if err := appJobSteps.keepUnikraft(cub, name, project, host.Service, host.Metro); err != nil {
			hostLine = fmt.Sprintf("Approving will not send production's settings to %s until you name it once more: %s repo deliver %s --unikraft %s/%s (%s).", host.Where, journal.PersonCub(owner), name, host.Metro, host.Service, firstLine(err))
		}
	}
	person := journal.PersonCub(owner)
	if !current {
		person += " --context " + context
	}
	lines := []string{haveSaid(name, req.From), stagingProductionSaid}
	if fromHost {
		lines = []string{hostHaveSaid(name, host), stagingProductionSaid}
		if len(host.Hidden) > 0 {
			lines = append(lines, hiddenOnHostSaid(name, host, person))
		} else if host.Left > 0 {
			lines = append(lines, leftOnHostSaid(host))
		}
	}
	if host != nil {
		lines = append(lines, liveOnApprovalSaid(name, host, differ, person))
		if host.Host == "Heroku" && host.StagingApp != "" {
			lines = append(lines, stagingToHerokuSaid(name, host, person))
		}
	}
	if hostLine != "" {
		lines = append(lines, hostLine)
	}
	lines = append(lines, nextSessionSaid)
	record := req.Record
	if record == "" {
		record = project
	}
	if line := carryAndCopyRecord(cub, owner, own, record); line != "" {
		lines = append(lines, line)
	}
	waits := waitsSaid(adopted, name, starting, person)
	if !fromHost || waits != nothingWaitsSaid {
		lines = append(lines, waits)
	}
	// An app on this machine with no host keeps reading its own files, so
	// the staging step ends with how to see a copy's settings in it.
	if req.Job == "staging" && host == nil && !named && !linkedToHost(project) {
		// A Procfile may also mean the app runs on Heroku as well. The
		// line on running the app stays last, as the step's one next step.
		if herokuHint(req.Job, project) != "" {
			lines = append(lines, fmt.Sprintf("If %s also runs on Heroku, name its Heroku app once, and approving a production change puts it live there too: %s repo deliver %s --heroku APP", name, person, name))
		}
		if kraftHint(req.Job, project) != "" {
			lines = append(lines, fmt.Sprintf("If %s also runs on Unikraft Cloud, name its service once, and approving a production change puts it live there too: %s repo deliver %s --unikraft SERVICE", name, person, name))
		}
		lines = append(lines, runWithCopySaid(person))
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// hostHaveSaid is the first line for an app started from its host: where
// production's settings were read, how many, what staging starts from, and
// that the host was not changed.
func hostHaveSaid(name string, h *promote.HostStart) string {
	staging := "staging starts with the same settings"
	switch {
	case h.Staging != nil && h.StagingWhere != "":
		staging = fmt.Sprintf("staging from the %s %s holds", words.Count(len(h.Staging), "setting"), h.StagingWhere)
	case h.Staging != nil:
		staging = fmt.Sprintf("staging from its %s", words.Count(len(h.Staging), "Preview setting"))
	}
	production := fmt.Sprintf("Production starts from the %s %s holds for production, and %s.", words.Count(len(h.Production), "setting"), h.Where, staging)
	if h.Kraftfile != "" {
		if h.Instances > 1 {
			production = fmt.Sprintf("%s's %d instances run with no environment of their own, so production starts from the %s in the %s's env:, which unikraft build puts in the image, and %s.", h.Where, h.Instances, words.Count(len(h.Production), "setting"), h.Kraftfile, staging)
		} else {
			production = fmt.Sprintf("%s's instance runs with no environment of its own, so production starts from the %s in the %s's env:, which unikraft build puts in the image, and %s.", h.Where, words.Count(len(h.Production), "setting"), h.Kraftfile, staging)
		}
	}
	if len(h.Production) == 0 {
		production = fmt.Sprintf("%s shows none of production's settings, so production starts with none, and %s.", h.Where, strings.Replace(staging, "the same settings", "none either", 1))
	}
	return fmt.Sprintf("%s now has a staging and a production copy of its settings, in a hub on this machine. %s Nothing on %s was changed, and no settings file was written in this folder.",
		name, production, h.Host)
}

// hiddenOnHostSaid names the settings the host will not show, which stay as
// they are until they are set through ConfigHub, with the command that does,
// and counts the others left there.
func hiddenOnHostSaid(name string, h *promote.HostStart, person string) string {
	n := len(h.Hidden)
	said := fmt.Sprintf("%s holds %s it will not show: %s. %s as %s until you set %s through ConfigHub, as a production change that waits for your approval: %s mini set %s %s=VALUE --variant live --change-desc WHY",
		h.Host, words.Count(n, "setting"), strings.Join(h.Hidden, ", "), words.Agree(n, "It stays", "They stay"), words.Agree(n, "it is", "they are"), words.Agree(n, "it", "them"), person, name, h.Hidden[0])
	if h.Left > 0 {
		said += fmt.Sprintf(". %d more %s on %s and out of the hub: credentials, or settings shared with another environment", h.Left, words.Agree(h.Left, "setting stays", "settings stay"), h.Host)
	}
	return said + "."
}

// leftOnHostSaid counts what stays on the host, never naming a value.
func leftOnHostSaid(h *promote.HostStart) string {
	which := "that cannot be read back, hold a credential, or are shared with another environment"
	switch h.Host {
	case "Fly":
		which = "that are Fly secrets, which cannot be read, are Fly's own, or hold a credential"
	case "Heroku":
		which = "that hold a credential, are set by the app's add-ons, such as DATABASE_URL, or are Heroku's own"
	case "Unikraft":
		which = words.Agree(h.Left, "that holds a credential", "that hold a credential")
	}
	return fmt.Sprintf("Left on %s as %s, and not in the hub: %s %s.", h.Host, words.Agree(h.Left, "it is", "they are"), words.Count(h.Left, "setting"), which)
}

// liveOnApprovalSaid is what approving does from now on, with the command,
// and, where the folder's files start production, which settings the host
// holds otherwise.
func liveOnApprovalSaid(name string, h *promote.HostStart, differ []string, person string) string {
	said := fmt.Sprintf("Approving a production change puts it live on %s. In a terminal of your own: %s variant approve --change-order %s; the first time, it asks you once whether production's settings go there.", h.Where, person, name)
	if h.Host == "Heroku" {
		said += " Heroku restarts the app each time its config vars change."
	}
	if h.Host == "Unikraft" {
		if h.Instances > 1 {
			said += fmt.Sprintf(" Each time, Unikraft rolls the service over to %d new instances of the same image with production's settings and stops the old ones.", h.Instances)
			if h.Left > 0 && h.Kraftfile == "" {
				said += fmt.Sprintf(" %s in the instances' environment %s handed to the new instances as %s, and ConfigHub does not keep or show %s.", words.Agree(h.Left, "The credential", "The credentials"), words.Agree(h.Left, "is", "are"), words.Agree(h.Left, "it is", "they are"), words.Agree(h.Left, "it", "them"))
			}
		} else {
			said += " Each time, Unikraft starts a new instance of the same image with production's settings and stops the old one."
			if h.Left > 0 && h.Kraftfile == "" {
				said += fmt.Sprintf(" %s in the instance's environment %s handed to each new instance as %s, and ConfigHub does not keep or show %s.", words.Agree(h.Left, "The credential", "The credentials"), words.Agree(h.Left, "is", "are"), words.Agree(h.Left, "it is", "they are"), words.Agree(h.Left, "it", "them"))
			}
		}
	}
	if len(differ) > 0 {
		said += fmt.Sprintf(" %s holds other values for production than your files for %s; the first change you approve sends your files' values there.", h.Where, strings.Join(differ, ", "))
	}
	return said
}

// stagingToHerokuSaid is the line for an app in a Heroku pipeline: staging
// can reach the pipeline's staging app, after the person's one yes.
func stagingToHerokuSaid(name string, h *promote.HostStart, person string) string {
	return fmt.Sprintf("Staging changes can reach Heroku app %s, the staging app, and never production. To send them there from now on, say yes once, in a terminal of your own: %s repo deliver %s --staging", h.StagingApp, person, name)
}

// carryAndCopyRecord puts what the plugin recorded for the folder before it
// was connected where the folder's sessions and the hub can both read it, and
// says so in one line; "" when nothing was recorded.
func carryAndCopyRecord(cub, owner, own, project string) string {
	changes, settings := recordCounts(project)
	if changes == 0 {
		return ""
	}
	// The folder's sessions run with the agent's configuration from now on,
	// and /confighub:why there reads the record in it.
	carried := journal.CarryRecord(owner, own, project)
	said, err := appJobSteps.copyRecord(cub, project)
	if err == nil {
		for _, l := range strings.Split(said, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "not copied:") || strings.HasPrefix(l, "not written:") {
				err = fmt.Errorf("%s", l)
				break
			}
		}
	}
	if err != nil {
		return fmt.Sprintf("Your app is connected, but what your agents changed here before today was not copied into the hub (%s). Run `cub agent push --yes` to copy it.", firstLine(err))
	}
	if carried != nil {
		return fmt.Sprintf("What your agents changed here before today is in the hub too: %s to %s, each with its request. Your agent's next sessions here could not be given it (%v).", words.Count(changes, "change"), words.Count(settings, "setting"), carried)
	}
	return fmt.Sprintf("What your agents changed here before today is in the hub too: %s to %s, each with its request.", words.Count(changes, "change"), words.Count(settings, "setting"))
}

// recordCounts counts the changes the plugin recorded to the folder's files,
// and the settings they changed.
func recordCounts(project string) (changes, settings int) {
	seen := map[string]bool{}
	for _, f := range journal.RecordHistory(project) {
		for _, st := range f.Steps {
			for _, v := range st.Values {
				changes++
				seen[f.File+"\x00"+v.Path] = true
			}
		}
	}
	return changes, len(seen)
}

func haveSaid(name, from string) string {
	if from != "" {
		return fmt.Sprintf("%s now starts from %s: it has %s's shared settings and keeps the values its own files set, with a staging and a production copy in the hub on this machine. Your files are unchanged.", name, from, from)
	}
	return fmt.Sprintf("%s now has a staging and a production copy of its settings, in a hub on this machine. Your files are unchanged.", name)
}

const (
	nothingWaitsSaid      = "Production has what your files hold, so nothing waits for you now."
	stagingProductionSaid = "Staging takes your agent's changes at once. Your agent can only propose changes to production; they wait for you."
	nextSessionSaid       = "Start a new Claude Code chat in this folder to load its staging-only key (Claude Code reads new folder permissions on startup)."
)

// runWithCopySaid says where production's approved settings go for an app
// with no host, and ends with how to run the app with staging's settings.
func runWithCopySaid(person string) string {
	return fmt.Sprintf("Your app keeps reading its own files, so what you approve for production reaches it only when you run it with %s mini preview --production, or write it to a file with %s mini pull. To see staging in your app now, ask your agent to run it with staging's settings, or run this in this folder: %s mini preview --staging", person, person, person)
}

// approveIn finds the approval adopt named, as it prints it to the person.
var approveIn = regexp.MustCompile(`(?:(?:mini|inbox) approve|variant approve --change-order) (\S+)`)

// waitsSaid is the last line: the one command for the person, in a terminal
// of their own, when production's first settings wait for them.
func waitsSaid(adopted, name string, starting bool, person string) string {
	target := ""
	for _, m := range approveIn.FindAllStringSubmatch(adopted, -1) {
		// The setup report's line on how to approve a change order the
		// person makes later names it NAME; nothing waits by that name.
		if !strings.HasSuffix(m[1], "/NAME") {
			target = m[1]
		}
	}
	if target == "" && starting {
		target = name + "-live"
	}
	if target == "" {
		return nothingWaitsSaid
	}
	return fmt.Sprintf("Production's first settings wait for your approval. Because Claude cannot self-approve production, review and approve them in your own terminal: %s variant approve --change-order %s", person, target)
}

// appsSaid lists the apps this folder can start from, leaving out its own.
// unknown is an app asked for that the hub does not hold.
func appsSaid(c cubclient.Client, own, unknown string) (string, error) {
	apps, err := appJobSteps.apps(c)
	if err != nil {
		return "", err
	}
	var others []string
	for _, a := range apps {
		if a != own {
			others = append(others, a)
		}
	}
	said := ""
	if unknown != "" {
		said = fmt.Sprintf("Nothing was changed: there is no app named %s in the hub on this machine.\n", unknown)
	}
	if len(others) == 0 {
		return said + noAppsYet + "\n", nil
	}
	return said + fmt.Sprintf("Apps in the hub on this machine this one can start from: %s. Type /confighub:start-from APP with one of them.\n", strings.Join(others, ", ")), nil
}

// hubApps lists the apps in the hub: each that has a staging and a
// production copy beside its shared settings.
func hubApps(c cubclient.Client) ([]string, error) {
	out, err := c.Run("space", "list", "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("the hub's apps could not be listed: %s", firstLine(err))
	}
	var rows []struct {
		Space struct{ Slug string }
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return nil, err
		}
	}
	slugs := map[string]bool{}
	for _, r := range rows {
		slugs[r.Space.Slug] = true
	}
	var apps []string
	for s := range slugs {
		if app, ok := strings.CutSuffix(s, "-base"); ok && slugs[app+"-staging"] && slugs[app+"-live"] {
			apps = append(apps, app)
		}
	}
	sort.Strings(apps)
	return apps, nil
}

// inFolder runs work with dir as the working directory.
func inFolder(dir string, work func() error) error {
	was, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	defer os.Chdir(was)
	return work()
}
