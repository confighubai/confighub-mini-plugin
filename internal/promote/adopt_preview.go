package promote

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"strings"
	"sync"
)

// Set all the existing folder's values with the one reason the owner gave.
// Explicit path protection also covers values already equal to their defaults.
func keepPreviewValues(c cubclient.Client, space string, values map[string]string, why string) error {
	if len(values) < 2 {
		return keepOwn(c, space, values, why)
	}
	var attrs []map[string]string
	protect := []string{"unit", "set-protection", "app", "--space", space}
	for _, key := range sortedKeys(values) {
		attrs = append(attrs, map[string]string{"ResourceType": "*", "AttributeName": key, "Path": key, "DataType": "string", "Value": values[key]})
		protect = append(protect, "--protect", "NoSchema:app:"+key)
	}
	param, err := json.Marshal(attrs)
	if err != nil {
		return err
	}
	if _, err = c.Run("function", "set", "--space", space, "--toolchain", "AppConfig/Env", "--protect", "--unit", "app", "--change-desc", why, "--", "set-attributes", string(param)); err != nil {
		return err
	}
	_, err = c.Run(protect...)
	return err
}

func preparePreviewWays(c cubclient.Client, app string) error {
	// Different Spaces and different workflows. Neither call can change the
	// Component's allowed workflows until both have succeeded.
	create := func(variant string) error {
		space := app + "-" + variant
		if _, err := c.Run("space", "update", "--patch", space, "--label", "Stage="+variant); err != nil {
			return err
		}
		_, err := c.Run("changeworkflow", "create", "--space", "workflows", space, "--stage", variant)
		return err
	}
	staging := make(chan error, 1)
	go func() { staging <- create("staging") }()
	previewErr := create("try-preview")
	stageErr := <-staging
	if stageErr != nil {
		return stageErr
	}
	if previewErr != nil {
		return previewErr
	}
	_, err := c.Run("component", "update", "--patch", app, "--allowed-change-workflow", fmt.Sprintf("workflows/%s-staging,workflows/%s-try-preview", app, app))
	return err
}

// The steps operate on distinct resources. Collect all results before returning
// so a failed setup cannot keep writing after the caller releases its lock.
func parallelSetup(steps ...func() error) error {
	results := make([]error, len(steps))
	var group sync.WaitGroup
	for i, step := range steps {
		group.Go(func() { results[i] = step() })
	}
	group.Wait()
	return errors.Join(results...)
}

func createKeptTry(c cubclient.Client, app string, preview *keptPreview, policiesReady bool) error {
	args := []string{"variant", "create", "try-preview", app + "-staging"}
	if policiesReady {
		args = append(args, "--stage", "try-preview")
	}
	if _, err := c.Run(args...); err != nil {
		return err
	}
	if !policiesReady {
		if err := preparePreviewWays(c, app); err != nil {
			return err
		}
	}
	for _, pair := range preview.settings {
		key, value, _ := strings.Cut(pair, "=")
		if err := keepOwn(c, app+"-try-preview", map[string]string{key: value}, preview.reason); err != nil {
			return err
		}
	}
	return nil
}

// A new local hub can prepare independent policies before the first Component
// is created. Strict creation preserves any existing object of the same name.
func createPreviewPolicies(c cubclient.Client, app, rules string) error {
	if _, err := c.Run("space", "create", "workflows", "--allow-exists"); err != nil {
		return err
	}
	draft, review, invocation := fileNames(app)
	createOpen := func(variant string) error {
		_, err := c.Run("changeworkflow", "create", "--space", "workflows", app+"-"+variant, "--stage", variant)
		return err
	}
	return parallelSetup(
		func() error { return createPreviewApproval(c, app+"-live", draft, review) },
		func() error { return createOpen("staging") },
		func() error { return createOpen("try-preview") },
		func() error {
			_, err := c.Run("space", "create", draft, "--where-trigger", rules)
			return err
		},
		func() error {
			_, err := c.Run("invocation", "create", invocation, "AppConfig/Env", "--space", "workflows", "--parameter", "attributes", "--", "set-attributes", "template:{{.Params.attributes}}")
			return err
		})
}

func createPreviewApproval(c cubclient.Client, live, draft, review string) error {
	id, err := me(c)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("the hub did not identify the owner")
	}

	args := []string{"changeworkflow", "create", "--space", "workflows", live + "-approval", "--stage", "live"}
	args = append(args, approvalPrerequisites(live, []string{id})...)
	args = append(args, "--stage-prerequisites", "live=approval")
	gate, err := c.Object("ChangeWorkflow", args...)
	if err != nil {
		return err
	}
	spec, err := fileReviewSpec(gate, draft)
	if err != nil {
		return err
	}
	body, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	_, err = c.Input(body, "changeworkflow", "create", review, "--space", "workflows", "--from-stdin")
	return err
}
