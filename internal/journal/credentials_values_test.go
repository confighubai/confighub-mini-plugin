package journal

import (
	"strings"
	"testing"
)

// Credentials inside values, in the forms an attacker found kept in clear.
func TestCredentialInsideAValue(t *testing.T) {
	for name, v := range map[string]string{
		"DATABASE_URL": "host=db user=shop password=Fict-Pass-1 dbname=shop",
		"JDBC_URL":     "jdbc:postgresql://db:5432/shop?user=shop&password=Fict-Pass-2",
		"REDIS_URL":    "redis://:Fict-Pass-3@redis:6379/0",
		"STORAGE":      "DefaultEndpointsProtocol=https;AccountName=shop;AccountKey=Fict+Key/9==;EndpointSuffix=core.windows.net",
		"BUS":          "Endpoint=sb://shop.servicebus.windows.net/;SharedAccessKeyName=send;SharedAccessKey=Fict+Key=",
		"REGISTRY":     "glpat-Fict0000000000000000000",
		"BLOB":         "https://shop.blob.core.windows.net/c?sv=2024&sig=Fict%2BSig",
		"Deployment/api/spec.template.spec.containers[api].env[SMTP_LOGIN].value": "mailer:Fict-Smtp-9999",
	} {
		if !Credential(name, v) {
			t.Errorf("%s=%s is not seen as a credential", name, v)
		}
	}
	for name, v := range map[string]string{
		"LOG_LEVEL":    "debug",
		"API_URL":      "https://api.shop.example/v1?region=eu&page=2",
		"DATABASE_URL": "postgres://db.shop:5432/shop",
		"FEATURES":     "checkout=on;search=off",
		"NAMESPACE":    "shop",
		"CACHE_MODE":   "bypass=true",
		"LOGIN_PAGE":   "/account/login",
		"LOGIN_HOST":   "smtp.shop.example:587",
	} {
		if Credential(name, v) {
			t.Errorf("%s=%s is seen as a credential", name, v)
		}
	}
}

// A command that sets a connection string with a password in it keeps neither
// the password in its text nor the value; a quoted ; does not cut it.
func TestCommandWithACredentialInAValue(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	cs := Commands(`kubectl set env deploy/api 'STORAGE=DefaultEndpointsProtocol=https;AccountName=x;AccountKey=Fict+Key==' REDIS_URL=redis://:Fict-Pass-3@redis:6379/0 SMTP_LOGIN=mailer:Fict-Smtp-9999`)
	if len(cs) != 1 {
		t.Fatalf("the quoted ; cut the command: %+v", cs)
	}
	c := cs[0]
	for _, secret := range []string{"Fict+Key==", "Fict-Pass-3", "Fict-Smtp-9999"} {
		if strings.Contains(c.Command, secret) {
			t.Errorf("the command keeps %s: %s", secret, c.Command)
		}
	}
	if len(c.Values) != 3 {
		t.Fatalf("values: %+v", c.Values)
	}
	for _, v := range c.Values {
		if !v.Hidden || v.New != "" {
			t.Errorf("not hidden: %+v", v)
		}
	}
}

func TestCommandsOfKeepsQuotesWhole(t *testing.T) {
	got := commandsOf(`kubectl annotate deploy/api note="cut; for the sale" && echo 'a|b' | wc -l; kubectl get pods`)
	want := []string{`kubectl annotate deploy/api note="cut; for the sale" `, ` echo 'a|b' `, ` wc -l`, ` kubectl get pods`}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("got %q", got)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	for line, changes := range map[string]bool{
		"kubectl scale deploy/api --replicas=3 --dry-run=client":    false,
		"kubectl apply -f k8s/ --dry-run=server":                    false,
		"cub variant promote api-live --dry-run":                    false,
		"kubectl scale deploy/api --replicas=3 --dry-run=none":      true,
		"cub variant approve api-base --change-order api-base/sale": true,
	} {
		cs := Commands(line)
		if len(cs) != 1 || cs[0].Changes != changes {
			t.Errorf("%s: %+v", line, cs)
		}
		if !changes && len(cs) == 1 && len(cs[0].Values) > 0 {
			t.Errorf("%s: a dry run sets values: %+v", line, cs[0].Values)
		}
	}
}

// A copy of a file, as a hub keeps it, holds no credential.
func TestMaskCredentials(t *testing.T) {
	env := "LOG_LEVEL=warn\nREGISTRY_AUTH=glpat-Fict0000000000000000000\nDATABASE_URL=host=db user=shop password=Fict-Pass-1\nCACHE_URL=redis://:Fict-Pass-3@redis:6379/0\n"
	out, masked := MaskCredentials(".env", []byte(env))
	for _, secret := range []string{"glpat-Fict", "Fict-Pass-1", "Fict-Pass-3"} {
		if strings.Contains(string(out), secret) {
			t.Errorf("kept %s:\n%s", secret, out)
		}
	}
	if !strings.Contains(string(out), "LOG_LEVEL=warn") || !strings.Contains(string(out), "host=db user=shop password="+notCopied) {
		t.Errorf("changed more than the credentials:\n%s", out)
	}
	if strings.Join(masked, ",") != "CACHE_URL,DATABASE_URL,REGISTRY_AUTH" {
		t.Errorf("masked: %v", masked)
	}
}

// A credential in a JSON patch is hidden in the command's text as well as in
// its values.
func TestCredentialInAPatchIsHiddenInTheCommand(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent")
	cs := Commands(`kubectl -n shop patch deploy api -p '{"spec":{"template":{"spec":{"containers":[{"name":"api","env":[{"name":"SMTP_LOGIN","value":"mailer:Fict-Smtp-9999"}]}]}}}}'`)
	if len(cs) != 1 || strings.Contains(cs[0].Command, "Fict-Smtp-9999") {
		t.Fatalf("the command keeps the credential: %+v", cs)
	}
}

// A request that names credentials in these forms keeps none of them.
func TestScrubRequestText(t *testing.T) {
	got := scrub(`run kubectl set env deploy/api SMTP_LOGIN=mailer:Fict-Smtp-9999 LOG_LEVEL=debug, then kubectl patch deploy api -p '{"env":[{"name":"MAIL_LOGIN","value":"mailer:Fict-Smtp-8888"},{"name":"DB_PASSWORD","value":"Fict-Db-7777"},{"name":"MODE","value":"fast"}]}'`, nil)
	for _, secret := range []string{"Fict-Smtp-9999", "Fict-Smtp-8888", "Fict-Db-7777"} {
		if strings.Contains(got, secret) {
			t.Errorf("kept %s: %s", secret, got)
		}
	}
	for _, kept := range []string{"LOG_LEVEL=debug", `"value":"fast"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("hid %s: %s", kept, got)
		}
	}
}
