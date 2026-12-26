// Package deploy_test asserts the repository-level deployment invariants of
// docs/operations/deployment.md (IMP-18): the Helm chart renders cleanly for
// staging and prod and the rendered manifests carry the security, routing and
// rollout contracts (Gateway API allowlist/timeouts/no-retry, no ops listener
// on the public Gateway, HPA/PDB/NetworkPolicy, probes, termination grace,
// migrate/seed hooks, canary carrier, secret inventory, monitoring rules).
//
// The tests shell out to `helm` (lint + template). When helm is not on PATH
// the test fails loudly with the install hint rather than silently passing;
// CI installs helm via azure/setup-helm@v4 (see .github/workflows/backend.yml).
package deploy_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// repoRoot is the repository root relative to backend/deploy (go test runs
// with the package directory as cwd).
const repoRoot = "../.."

func chartDir() string { return filepath.Join(repoRoot, "deploy", "helm", "sass-platform") }

func helmBinary(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("helm")
	if err != nil {
		t.Fatalf("helm not found on PATH (%v); install helm v4.3.3 to run the deploy manifest tests (CI uses azure/setup-helm@v4)", err)
	}
	return path
}

// render runs `helm template` for an environment and returns the decoded
// multi-document YAML objects plus the raw output.
func render(t *testing.T, env string, extra ...string) ([]map[string]any, string) {
	t.Helper()
	helm := helmBinary(t)
	args := []string{
		"template", "sass-platform", chartDir(),
		"-n", namespaceFor(env),
		"-f", filepath.Join(chartDir(), "values-"+env+".yaml"),
	}
	args = append(args, extra...)
	cmd := exec.Command(helm, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("helm template (%s) failed: %v\nstderr: %s", env, err, stderr.String())
	}
	docs := decodeDocs(t, stdout.Bytes())
	return docs, stdout.String()
}

func namespaceFor(env string) string {
	if env == "prod" {
		return "sass-platform"
	}
	return "sass-platform-" + env
}

func decodeDocs(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var docs []map[string]any
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("yaml decode: %v", err)
		}
		if len(doc) == 0 {
			continue
		}
		docs = append(docs, doc)
	}
	return docs
}

// doc is a small navigation helper over decoded YAML maps.
type doc map[string]any

func (d doc) get(path ...string) any {
	var cur any = map[string]any(d)
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[p]
		if !ok {
			return nil
		}
	}
	return cur
}

func (d doc) str(path ...string) string {
	v := d.get(path...)
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (d doc) list(path ...string) []any {
	if v, ok := d.get(path...).([]any); ok {
		return v
	}
	return nil
}

func (d doc) kind() string { return d.str("kind") }
func (d doc) name() string { return d.str("metadata", "name") }
func (d doc) labels() doc  { return doc(nil) } // replaced by labelsOf
func (d doc) obj(path ...string) doc {
	m, _ := d.get(path...).(map[string]any)
	return doc(m)
}

func find(docs []map[string]any, kind, name string) doc {
	for _, d := range docs {
		dd := doc(d)
		if dd.kind() == kind && dd.name() == name {
			return dd
		}
	}
	return nil
}

func findAll(docs []map[string]any, kind string) []doc {
	var out []doc
	for _, d := range docs {
		dd := doc(d)
		if dd.kind() == kind {
			out = append(out, dd)
		}
	}
	return out
}

func labelsOf(d doc) map[string]any {
	m, _ := d.get("metadata", "labels").(map[string]any)
	return m
}

func componentOf(d doc) string {
	if s, ok := labelsOf(d)["app.kubernetes.io/component"].(string); ok {
		return s
	}
	return ""
}

func stringsOf(v any) []string {
	out := []string{}
	if list, ok := v.([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// num converts a yaml.v3-decoded number (int or float64) to float64.
func num(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case float64:
		return n
	}
	return -1
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// envValue returns the value of an env var from a container spec (either the
// literal value or the secretKeyRef key prefixed with "secret:").
func envValue(c doc, name string) (string, bool) {
	env, _ := c.get("env").([]any)
	for _, e := range env {
		m, _ := e.(map[string]any)
		if m == nil || m["name"] != name {
			continue
		}
		if v, ok := m["value"].(string); ok {
			return v, true
		}
		if vf, ok := m["valueFrom"].(map[string]any); ok {
			if skr, ok := vf["secretKeyRef"].(map[string]any); ok {
				key, _ := skr["key"].(string)
				return "secret:" + key, true
			}
		}
	}
	return "", false
}

func container(t *testing.T, d doc) doc {
	t.Helper()
	cs, _ := d.get("spec", "template", "spec", "containers").([]any)
	if len(cs) == 0 {
		t.Fatalf("%s %s has no containers", d.kind(), d.name())
	}
	c, _ := cs[0].(map[string]any)
	return doc(c)
}

// T-DEP-DEPLOYMENT.md §9 (repo-checkable): helm lint passes for both
// environments, and helm template renders every expected kind with no errors.
func TestHelmLintAndTemplate(t *testing.T) {
	helm := helmBinary(t)
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			cmd := exec.Command(helm, "lint", chartDir(), "-f", filepath.Join(chartDir(), "values-"+env+".yaml"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("helm lint (%s) failed: %v\n%s", env, err, out)
			}
			docs, raw := render(t, env)
			if len(docs) == 0 || strings.TrimSpace(raw) == "" {
				t.Fatal("helm template produced no manifests")
			}
			for _, want := range []struct{ kind, name string }{
				{"Deployment", "gateway"}, {"Deployment", "console-api"},
				{"Deployment", "usage"}, {"Deployment", "ops-api"}, {"Deployment", "web"},
				{"Job", "migrate"}, {"Job", "seed-catalog"},
				{"Gateway", "sass-platform-gw"}, {"Gateway", "sass-platform-internal-gw"},
				{"HTTPRoute", "api-v1"}, {"HTTPRoute", "console-web"}, {"HTTPRoute", "ops-web"},
				{"Secret", "sass-platform-secrets"},
			} {
				if find(docs, want.kind, want.name) == nil {
					t.Errorf("missing %s %s in %s render", want.kind, want.name, env)
				}
			}
		})
	}
}

// deployment.md §5: replicas / requests / limits exactly per the table, HPA
// and PDB only where specified, rolling 25%/25%, terminationGracePeriodSeconds
// 75 on every Deployment, probes /healthz + /readyz (web /), metrics :6060.
func TestWorkloadRolloutAndResourceInvariants(t *testing.T) {
	type want struct {
		replicas         float64
		reqCPU, reqMem   string
		limCPU, limMem   string
		probePath        string
		hasMetricsPort   bool
		hpaMin, hpaMax   float64
		hpaEnabledInProd bool
		pdbInProd        bool
	}
	wants := map[string]want{
		"gateway":     {2, "200m", "256Mi", "1", "1Gi", "/readyz", true, 2, 6, true, true},
		"console-api": {2, "100m", "128Mi", "500m", "512Mi", "/readyz", true, 2, 4, true, true},
		"usage":       {1, "100m", "256Mi", "1", "1Gi", "/readyz", true, 0, 0, false, false},
		"ops-api":     {1, "50m", "64Mi", "200m", "256Mi", "/readyz", true, 0, 0, false, false},
		"web":         {2, "200m", "256Mi", "1", "1Gi", "/", false, 2, 4, true, true},
	}
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			docs, _ := render(t, env)
			// One Deployment per workload (plus the canary only when enabled).
			if got := len(findAll(docs, "Deployment")); got != 5 {
				t.Fatalf("Deployments = %d, want 5 (canary disabled by default)", got)
			}
			for _, w := range []string{"gateway", "console-api", "usage", "ops-api", "web"} {
				d := find(docs, "Deployment", w)
				if d == nil {
					t.Fatalf("missing Deployment %s", w)
				}
				spec := d.obj("spec")
				exp := wants[w]
				replicas := spec.get("replicas")
				if env == "staging" {
					exp.replicas = 1
				}
				if num(replicas) != exp.replicas {
					t.Errorf("%s replicas (%s) = %v, want %v", w, env, replicas, exp.replicas)
				}
				// Rolling update 25%/25%.
				ru := spec.obj("strategy", "rollingUpdate")
				if ru.str("maxUnavailable") != "25%" || ru.str("maxSurge") != "25%" {
					t.Errorf("%s rollingUpdate = maxUnavailable %q maxSurge %q, want 25%%/25%%",
						w, ru.str("maxUnavailable"), ru.str("maxSurge"))
				}
				pod := d.obj("spec", "template", "spec")
				if num(pod.get("terminationGracePeriodSeconds")) != 75 {
					t.Errorf("%s terminationGracePeriodSeconds = %v, want 75", w, pod.get("terminationGracePeriodSeconds"))
				}
				c := container(t, d)
				if c.get("resources", "requests", "cpu") != exp.reqCPU ||
					c.get("resources", "requests", "memory") != exp.reqMem ||
					c.get("resources", "limits", "cpu") != exp.limCPU ||
					c.get("resources", "limits", "memory") != exp.limMem {
					t.Errorf("%s resources requests=%v limits=%v, want %s/%s -> %s/%s",
						w, c.get("resources", "requests"), c.get("resources", "limits"),
						exp.reqCPU, exp.reqMem, exp.limCPU, exp.limMem)
				}
				// Probes.
				if got := c.str("livenessProbe", "httpGet", "path"); got != "/healthz" && env != "" && w != "web" {
					t.Errorf("%s liveness path = %q, want /healthz", w, got)
				}
				if w == "web" {
					if c.str("livenessProbe", "httpGet", "path") != "/" || c.str("readinessProbe", "httpGet", "path") != "/" {
						t.Errorf("web probes must target / (got liveness %q readiness %q)",
							c.str("livenessProbe", "httpGet", "path"), c.str("readinessProbe", "httpGet", "path"))
					}
				} else if c.str("readinessProbe", "httpGet", "path") != exp.probePath {
					t.Errorf("%s readiness path = %q, want %q", w, c.str("readinessProbe", "httpGet", "path"), exp.probePath)
				}
				// Metrics port + pprof off for Go services.
				if exp.hasMetricsPort {
					found := false
					ports, _ := c.get("ports").([]any)
					for _, p := range ports {
						pm, _ := p.(map[string]any)
						if pm["name"] == "metrics" && num(pm["containerPort"]) == 6060 {
							found = true
						}
					}
					if !found {
						t.Errorf("%s has no metrics containerPort 6060: %v", w, c.get("ports"))
					}
					if v, _ := envValue(c, "DEV_SERVER_PPROF"); v != "false" {
						t.Errorf("%s DEV_SERVER_PPROF = %q, want false", w, v)
					}
					if v, _ := envValue(c, "PROM_METRICS_PORT"); v != "6060" {
						t.Errorf("%s PROM_METRICS_PORT = %q, want 6060", w, v)
					}
				}
			}
			// Web-only env: CONSOLE_API_URL / OPS_API_URL target cluster Services.
			webC := container(t, find(docs, "Deployment", "web"))
			if v, _ := envValue(webC, "CONSOLE_API_URL"); !strings.Contains(v, "console-api.") || !strings.Contains(v, ":8080") {
				t.Errorf("web CONSOLE_API_URL = %q, want http://console-api.<ns>.svc.cluster.local:8080", v)
			}
			if v, _ := envValue(webC, "OPS_API_URL"); !strings.Contains(v, "ops-api.") || !strings.Contains(v, ":8080") {
				t.Errorf("web OPS_API_URL = %q, want http://ops-api.<ns>.svc.cluster.local:8080", v)
			}
			// Support entry (observability.md §7.4): SUPPORT_EMAIL/SUPPORT_LINK
			// are consumed by web only (sidebar 「需要帮助？」); console-api does
			// not read them (no dead env).
			if v, _ := envValue(webC, "SUPPORT_EMAIL"); v == "" {
				t.Errorf("web SUPPORT_EMAIL is empty, want the support email value")
			}
			if v, _ := envValue(webC, "SUPPORT_LINK"); v == "" {
				t.Errorf("web SUPPORT_LINK is empty, want the support link value")
			}
			for _, name := range []string{"SUPPORT_EMAIL", "SUPPORT_LINK"} {
				if _, ok := envValue(container(t, find(docs, "Deployment", "console-api")), name); ok {
					t.Errorf("console-api must not inject unused %s", name)
				}
			}
			// Gateway env wiring.
			gwC := container(t, find(docs, "Deployment", "gateway"))
			for _, name := range []string{
				"DATABASE_URL", "REDIS_ADDR", "REDIS_PASSWORD", "X_PLATFORM_SERVICE_TOKEN",
				"ROUTER_ENDPOINTS", "METERING_SPOOL_DIR", "CANARY_MODE", "CANARY_PROJECTS",
				"CANARY_GATEWAY_ENDPOINTS", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_SAMPLING_RATIO",
			} {
				if _, ok := envValue(gwC, name); !ok {
					t.Errorf("gateway missing env %s", name)
				}
			}
			if v, _ := envValue(gwC, "CANARY_MODE"); v != "false" {
				t.Errorf("stable gateway CANARY_MODE = %q, want false", v)
			}
			if v, _ := envValue(gwC, "CANARY_PROJECTS"); v != "canary:projects" {
				t.Errorf("gateway CANARY_PROJECTS = %q, want canary:projects", v)
			}
			// Distinct console / ops session secrets.
			cc := container(t, find(docs, "Deployment", "console-api"))
			oc := container(t, find(docs, "Deployment", "ops-api"))
			if v, _ := envValue(cc, "SESSION_SECRET"); v != "secret:SESSION_SECRET" {
				t.Errorf("console-api SESSION_SECRET = %q, want secret:SESSION_SECRET", v)
			}
			if v, _ := envValue(oc, "OPS_SESSION_SECRET"); v != "secret:OPS_SESSION_SECRET" {
				t.Errorf("ops-api OPS_SESSION_SECRET = %q, want secret:OPS_SESSION_SECRET", v)
			}
			if v, _ := envValue(oc, "RETIRE_NOTICE_DAYS"); v != "30" {
				t.Errorf("ops-api RETIRE_NOTICE_DAYS = %q, want 30", v)
			}
			// OTEL sampling: staging 1.0, prod 0.1.
			wantRatio := "1.0"
			if env == "prod" {
				wantRatio = "0.1"
			}
			if v, _ := envValue(gwC, "OTEL_SAMPLING_RATIO"); v != wantRatio {
				t.Errorf("%s gateway OTEL_SAMPLING_RATIO = %q, want %q", env, v, wantRatio)
			}

			// HPA / PDB: prod has 3 HPAs and 3 PDBs with the exact ranges; staging has none.
			hpas := findAll(docs, "HorizontalPodAutoscaler")
			pdbs := findAll(docs, "PodDisruptionBudget")
			if env == "staging" {
				if len(hpas) != 0 || len(pdbs) != 0 {
					t.Errorf("staging should not render HPA/PDB (hpa=%d pdb=%d)", len(hpas), len(pdbs))
				}
			} else {
				if len(hpas) != 3 {
					t.Errorf("prod HPAs = %d, want 3", len(hpas))
				}
				if len(pdbs) != 3 {
					t.Errorf("prod PDBs = %d, want 3", len(pdbs))
				}
				for _, w := range []string{"gateway", "console-api", "web"} {
					h := find(docs, "HorizontalPodAutoscaler", w)
					if h == nil {
						t.Errorf("prod missing HPA %s", w)
						continue
					}
					exp := wants[w]
					if num(h.get("spec", "minReplicas")) != exp.hpaMin || num(h.get("spec", "maxReplicas")) != exp.hpaMax {
						t.Errorf("HPA %s min/max = %v/%v, want %v/%v", w, h.get("spec", "minReplicas"), h.get("spec", "maxReplicas"), exp.hpaMin, exp.hpaMax)
					}
					ms, _ := h.get("spec", "metrics").([]any)
					if len(ms) == 0 {
						t.Errorf("HPA %s has no metrics", w)
					} else {
						m0, _ := ms[0].(map[string]any)
						res, _ := m0["resource"].(map[string]any)
						tgt, _ := res["target"].(map[string]any)
						if num(tgt["averageUtilization"]) != 70 || res["name"] != "cpu" {
							t.Errorf("HPA %s metric = %v, want cpu averageUtilization 70", w, m0)
						}
					}
					p := find(docs, "PodDisruptionBudget", w)
					if p == nil {
						t.Errorf("prod missing PDB %s", w)
						continue
					}
					if num(p.get("spec", "minAvailable")) != 1 {
						t.Errorf("PDB %s minAvailable = %v, want 1", w, p.get("spec", "minAvailable"))
					}
				}
			}
		})
	}
}

// deployment.md §5: NetworkPolicies for the five workloads; metrics :6060 only
// from the monitoring namespace; gateway ingress only from the public Gateway;
// console-api/ops-api ingress only from web.
func TestNetworkPolicyInvariants(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			docs, _ := render(t, env)
			nps := findAll(docs, "NetworkPolicy")
			if len(nps) != 5 {
				t.Fatalf("NetworkPolicies = %d, want 5", len(nps))
			}
			for _, w := range []string{"gateway", "console-api", "usage", "ops-api", "web"} {
				if find(docs, "NetworkPolicy", w) == nil {
					t.Errorf("missing NetworkPolicy %s", w)
				}
			}
			checkIngress := func(name string, wantSources ...string) {
				np := find(docs, "NetworkPolicy", name)
				raw, _ := json.Marshal(np.get("spec", "ingress"))
				s := string(raw)
				for _, src := range wantSources {
					if !strings.Contains(s, src) {
						t.Errorf("NetworkPolicy %s ingress missing source %q: %s", name, src, s)
					}
				}
			}
			checkIngress("gateway", "sass-platform-gw")
			if np := find(docs, "NetworkPolicy", "gateway"); np != nil {
				raw, _ := json.Marshal(np.get("spec", "ingress"))
				if strings.Contains(string(raw), "sass-platform-internal-gw") || strings.Contains(string(raw), `component":"web`) {
					t.Errorf("gateway NetworkPolicy must allow only the public Gateway + monitoring: %s", raw)
				}
			}
			checkIngress("console-api", `app.kubernetes.io/component":"web"`)
			checkIngress("ops-api", `app.kubernetes.io/component":"web"`)
			// usage has no app ingress, only the monitoring metrics rule.
			if np := find(docs, "NetworkPolicy", "usage"); np != nil {
				ing, _ := np.get("spec", "ingress").([]any)
				for _, rule := range ing {
					raw, _ := json.Marshal(rule)
					if strings.Contains(string(raw), "component") {
						t.Errorf("usage must not allow app ingress: %s", raw)
					}
				}
			}
			checkIngress("web", "sass-platform-gw", "sass-platform-internal-gw")
			// Review A18: staging/prod narrow egress to private ranges (not
			// 0.0.0.0/0) for the Go services (web has pod-selector egress).
			for _, w := range []string{"gateway", "console-api", "usage", "ops-api"} {
				np := find(docs, "NetworkPolicy", w)
				eg, _ := json.Marshal(np.get("spec", "egress"))
				if strings.Contains(string(eg), `"cidr":"0.0.0.0/0"`) {
					t.Errorf("NetworkPolicy %s egress allows 0.0.0.0/0 in %s: %s", w, env, eg)
				}
				if !strings.Contains(string(eg), `10.0.0.0/8`) {
					t.Errorf("NetworkPolicy %s egress missing narrowed allowedCIDRs in %s: %s", w, env, eg)
				}
			}
			// Every policy allows metrics :6060 from monitoring only.
			for _, np := range nps {
				raw, _ := json.Marshal(np.get("spec", "ingress"))
				if !strings.Contains(string(raw), "monitoring") || !strings.Contains(string(raw), "metrics") {
					t.Errorf("NetworkPolicy %s missing monitoring metrics rule: %s", np.name(), raw)
				}
			}
		})
	}
}

// deployment.md §2.2: public Gateway exposes api.<domain> + console.<domain>
// only (no ops listener/route); api HTTPRoute has the exact path allowlist,
// timeouts.request 35m and NO retry; console → web; HTTP 80 → 301 HTTPS;
// internal Gateway exposes ops.<domain> → web /ops; TLS secret referenced.
func TestGatewayAPIInvariants(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			docs, _ := render(t, env)
			valuesRaw, err := os.ReadFile(filepath.Join(chartDir(), "values-"+env+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			// Extract the domain values from the environment values file.
			var vf struct {
				Domains struct {
					API     string `yaml:"api"`
					Console string `yaml:"console"`
					Ops     string `yaml:"ops"`
				} `yaml:"domains"`
				TLS struct {
					SecretName string `yaml:"secretName"`
				} `yaml:"tls"`
			}
			if err := yaml.Unmarshal(valuesRaw, &vf); err != nil {
				t.Fatalf("values-%s.yaml: %v", env, err)
			}
			apiHost, consoleHost, opsHost := vf.Domains.API, vf.Domains.Console, vf.Domains.Ops
			if apiHost == "" || consoleHost == "" || opsHost == "" {
				t.Fatalf("values-%s.yaml missing domains: %+v", env, vf.Domains)
			}
			tlsSecret := vf.TLS.SecretName
			if tlsSecret == "" {
				t.Fatalf("values-%s.yaml missing tls.secretName", env)
			}

			pub := find(docs, "Gateway", "sass-platform-gw")
			internal := find(docs, "Gateway", "sass-platform-internal-gw")
			if pub == nil || internal == nil {
				t.Fatalf("missing public or internal Gateway")
			}
			for _, g := range []doc{pub, internal} {
				if g.str("spec", "gatewayClassName") != "higress-gateway" {
					t.Errorf("%s gatewayClassName = %q, want higress-gateway", g.name(), g.str("spec", "gatewayClassName"))
				}
			}
			// Public Gateway: listeners are api/console only; no ops listener.
			pubListeners, _ := pub.get("spec", "listeners").([]any)
			pubHosts := map[string]bool{}
			httpsListeners := 0
			for _, l := range pubListeners {
				lm, _ := l.(map[string]any)
				host, _ := lm["hostname"].(string)
				pubHosts[host] = true
				if host == opsHost {
					t.Errorf("public Gateway must not expose ops.<domain> listener: %v", lm)
				}
				if lm["protocol"] == "HTTPS" {
					httpsListeners++
					rawL, _ := json.Marshal(lm["tls"])
					if !strings.Contains(string(rawL), tlsSecret) {
						t.Errorf("HTTPS listener %v does not reference TLS secret %s", lm["name"], tlsSecret)
					}
				}
				if lm["protocol"] == "HTTP" && num(lm["port"]) != 80 {
					t.Errorf("HTTP listener port = %v, want 80", lm["port"])
				}
			}
			if !pubHosts[apiHost] || !pubHosts[consoleHost] {
				t.Errorf("public Gateway hosts = %v, want api=%s and console=%s", sortedKeys(boolMapToAny(pubHosts)), apiHost, consoleHost)
			}
			if httpsListeners != 2 {
				t.Errorf("public Gateway HTTPS listeners = %d, want 2 (api + console)", httpsListeners)
			}
			// Internal Gateway: ops host only.
			intListeners, _ := internal.get("spec", "listeners").([]any)
			intHosts := map[string]bool{}
			for _, l := range intListeners {
				lm, _ := l.(map[string]any)
				host, _ := lm["hostname"].(string)
				intHosts[host] = true
				if host == apiHost || host == consoleHost {
					t.Errorf("internal Gateway must not expose public host %s", host)
				}
			}
			if !intHosts[opsHost] {
				t.Errorf("internal Gateway hosts = %v, want ops=%s", sortedKeys(boolMapToAny(intHosts)), opsHost)
			}
			// Internal Gateway must not be given a public address.
			if addrs := internal.list("spec", "addresses"); len(addrs) > 0 {
				t.Errorf("internal Gateway must not have static public addresses: %v", addrs)
			}
			// Cert-manager Certificate: exactly the three environment hostnames,
			// with no accidental "api." prefix duplication (values hold full hosts).
			cert := find(docs, "Certificate", tlsSecret)
			if cert == nil {
				t.Fatalf("missing cert-manager Certificate %q (tls.certManager.enabled=true)", tlsSecret)
			}
			dnsNames := stringsOf(cert.get("spec", "dnsNames"))
			wantDNS := []string{apiHost, consoleHost, opsHost}
			if len(dnsNames) != len(wantDNS) {
				t.Errorf("Certificate dnsNames = %v, want %v", dnsNames, wantDNS)
			}
			for _, w := range wantDNS {
				if !hasString(dnsNames, w) {
					t.Errorf("Certificate dnsNames = %v, missing %s", dnsNames, w)
				}
			}
			for _, n := range dnsNames {
				if strings.Contains(n, "api.api.") || n == "api."+apiHost {
					t.Errorf("Certificate dnsNames contains malformed host %q", n)
				}
			}
			if cert.str("spec", "secretName") != tlsSecret {
				t.Errorf("Certificate secretName = %q, want %q", cert.str("spec", "secretName"), tlsSecret)
			}

			// HTTPRoutes: map by name and validate.
			apiRoute := find(docs, "HTTPRoute", "api-v1")
			consoleRoute := find(docs, "HTTPRoute", "console-web")
			opsRoute := find(docs, "HTTPRoute", "ops-web")
			pubRedirect := find(docs, "HTTPRoute", "public-https-redirect")
			intRedirect := find(docs, "HTTPRoute", "internal-https-redirect")
			if apiRoute == nil || consoleRoute == nil || opsRoute == nil || pubRedirect == nil || intRedirect == nil {
				t.Fatalf("missing HTTPRoute(s)")
			}
			// No HTTPRoute on the public Gateway may reference the ops host.
			for _, r := range findAll(docs, "HTTPRoute") {
				parents, _ := json.Marshal(r.get("spec", "parentRefs"))
				hosts := stringsOf(r.get("spec", "hostnames"))
				isPublic := strings.Contains(string(parents), `"name":"sass-platform-gw"`)
				if isPublic && hasString(hosts, opsHost) {
					t.Errorf("public HTTPRoute %s must not route ops host %s", r.name(), opsHost)
				}
				if isPublic {
					// Backends reachable from the public Gateway: gateway + web only.
					rawR, _ := json.Marshal(r.get("spec", "rules"))
					for _, forbidden := range []string{"console-api", "ops-api", "usage"} {
						if strings.Contains(string(rawR), `"name":"`+forbidden+`"`) {
							t.Errorf("public HTTPRoute %s must not backendRef %s", r.name(), forbidden)
						}
					}
				}
			}
			// api-v1: parent https-api, host api.<domain>, exact allowlist, timeouts 35m, no retry.
			if parents, _ := json.Marshal(apiRoute.get("spec", "parentRefs")); !strings.Contains(string(parents), "https-api") {
				t.Errorf("api-v1 parentRefs = %s, want https-api listener", parents)
			}
			if hosts := stringsOf(apiRoute.get("spec", "hostnames")); len(hosts) != 1 || hosts[0] != apiHost {
				t.Errorf("api-v1 hostnames = %v, want [%s]", hosts, apiHost)
			}
			rules := apiRoute.list("spec", "rules")
			if len(rules) == 0 {
				t.Fatal("api-v1 has no rules")
			}
			rule, _ := rules[0].(map[string]any)
			if got := rule["timeouts"]; got == nil {
				t.Fatal("api-v1 rule missing timeouts")
			} else {
				tm, _ := got.(map[string]any)
				if tm["request"] != "35m" {
					t.Errorf("api-v1 timeouts.request = %v, want 35m", tm["request"])
				}
				if _, ok := tm["backendRequest"]; ok {
					t.Errorf("api-v1 must not set timeouts.backendRequest: %v", tm)
				}
			}
			// No retry anywhere on the api route (or any public route).
			if strings.Contains(strings.ToLower(rawFor(apiRoute)), "retry") {
				t.Errorf("api-v1 must not configure retry: %s", rawFor(apiRoute))
			}
			for _, r := range findAll(docs, "HTTPRoute") {
				parents, _ := json.Marshal(r.get("spec", "parentRefs"))
				if strings.Contains(string(parents), `"name":"sass-platform-gw"`) && strings.Contains(strings.ToLower(rawFor(r)), "retry") {
					t.Errorf("public HTTPRoute %s must not configure retry", r.name())
				}
			}
			// Exact allowlist of 4 (path, method) matches.
			type pm struct{ path, method, ptype string }
			gotMatches := map[pm]bool{}
			matches, _ := rule["matches"].([]any)
			for _, m := range matches {
				mm, _ := m.(map[string]any)
				path, _ := mm["path"].(map[string]any)
				pmv := pm{path: strOf(path["value"]), method: strOf(mm["method"]), ptype: strOf(path["type"])}
				gotMatches[pmv] = true
			}
			wantMatches := []pm{
				{"/v1/chat/completions", "POST", "Exact"},
				{"/v1/embeddings", "POST", "Exact"},
				{"/v1/models", "GET", "Exact"},
				{"/v1/models/[^/]+", "GET", "RegularExpression"},
			}
			if len(gotMatches) != len(wantMatches) {
				t.Errorf("api-v1 matches = %d, want %d: %v", len(gotMatches), len(wantMatches), gotMatches)
			}
			for _, w := range wantMatches {
				if !gotMatches[w] {
					t.Errorf("api-v1 missing match %+v; got %v", w, gotMatches)
				}
			}
			// backendRef → gateway:8080.
			brefs, _ := rule["backendRefs"].([]any)
			if len(brefs) != 1 {
				t.Fatalf("api-v1 backendRefs = %v", brefs)
			}
			br, _ := brefs[0].(map[string]any)
			if br["name"] != "gateway" || num(br["port"]) != 8080 {
				t.Errorf("api-v1 backendRef = %v, want gateway:8080", br)
			}
			// console-web: https-console, all paths → web:3000.
			if hosts := stringsOf(consoleRoute.get("spec", "hostnames")); !hasString(hosts, consoleHost) {
				t.Errorf("console-web hostnames = %v, want %s", hosts, consoleHost)
			}
			crules, _ := consoleRoute.get("spec", "rules").([]any)
			crule, _ := crules[0].(map[string]any)
			cbrefs, _ := crule["backendRefs"].([]any)
			cbr, _ := cbrefs[0].(map[string]any)
			if cbr["name"] != "web" || num(cbr["port"]) != 3000 {
				t.Errorf("console-web backendRef = %v, want web:3000", cbr)
			}
			// ops-web: internal Gateway, /ops prefix → web:3000.
			if parents, _ := json.Marshal(opsRoute.get("spec", "parentRefs")); !strings.Contains(string(parents), "sass-platform-internal-gw") {
				t.Errorf("ops-web must attach to the internal Gateway: %s", parents)
			}
			if hosts := stringsOf(opsRoute.get("spec", "hostnames")); !hasString(hosts, opsHost) {
				t.Errorf("ops-web hostnames = %v, want %s", hosts, opsHost)
			}
			oraw := rawFor(opsRoute)
			if !strings.Contains(oraw, `"value":"/ops"`) || !strings.Contains(oraw, `"name":"web"`) || !strings.Contains(oraw, `"port":3000`) {
				t.Errorf("ops-web rule = %s, want /ops prefix → web:3000", oraw)
			}
			// HTTP 80 → 301 HTTPS redirects: public fetch redirect on both public hosts, internal on ops.
			for _, rd := range []doc{pubRedirect, intRedirect} {
				rraw := rawFor(rd)
				if !strings.Contains(rraw, `"scheme":"https"`) || !strings.Contains(rraw, `"statusCode":301`) {
					t.Errorf("%s missing https 301 RequestRedirect: %s", rd.name(), rraw)
				}
			}
			if hosts := stringsOf(pubRedirect.get("spec", "hostnames")); !hasString(hosts, apiHost) || !hasString(hosts, consoleHost) || hasString(hosts, opsHost) {
				t.Errorf("public redirect hostnames = %v", hosts)
			}
			// Public console.<domain> must not serve /ops (deployment.md §9):
			// the web Deployment restricts /ops* to the internal ops host via
			// OPS_ALLOWED_HOSTS (web/src/proxy.ts returns 404 otherwise).
			webC := container(t, find(docs, "Deployment", "web"))
			if v, ok := envValue(webC, "OPS_ALLOWED_HOSTS"); !ok || v != opsHost {
				t.Errorf("web OPS_ALLOWED_HOSTS = %q (present=%v), want %q", v, ok, opsHost)
			}
		})
	}
}

func rawFor(d doc) string {
	b, _ := json.Marshal(d)
	return string(b)
}

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolMapToAny(m map[string]bool) map[string]any {
	out := map[string]any{}
	for k := range m {
		out[k] = true
	}
	return out
}

// deployment.md §7 + §6.2: migrate pre-upgrade hook (advisory-lock capable
// migrate binary from the same-SHA image) and seed-catalog post hook; canary
// Deployment/Service rendered on canary.enabled with CANARY_MODE=true and the
// stable gateway target.
func TestJobsAndCanaryInvariants(t *testing.T) {
	docs, _ := render(t, "prod")
	mig := find(docs, "Job", "migrate")
	if mig == nil {
		t.Fatal("missing migrate Job")
	}
	hook := mig.str("metadata", "annotations", "helm.sh/hook")
	if !strings.Contains(hook, "pre-upgrade") || !strings.Contains(hook, "pre-install") {
		t.Errorf("migrate helm.sh/hook = %q, want pre-install,pre-upgrade", hook)
	}
	mc := container(t, mig)
	if mc.str("command", "0") != "/app/migrate" && !strings.HasPrefix(strings.Join(stringsOf(mc.get("command")), " "), "/app/migrate migrate") {
		t.Errorf("migrate command = %v, want /app/migrate migrate", mc.get("command"))
	}
	if !strings.Contains(mc.str("image"), "/console-api:") {
		t.Errorf("migrate image = %q, want the console-api image (bundles /app/migrate)", mc.str("image"))
	}
	seed := find(docs, "Job", "seed-catalog")
	if seed == nil {
		t.Fatal("missing seed-catalog Job")
	}
	shook := seed.str("metadata", "annotations", "helm.sh/hook")
	if !strings.Contains(shook, "post-install") || !strings.Contains(shook, "post-upgrade") {
		t.Errorf("seed-catalog helm.sh/hook = %q, want post-install,post-upgrade", shook)
	}
	sc := container(t, seed)
	if !strings.Contains(strings.Join(stringsOf(sc.get("command")), " "), "seed-catalog") {
		t.Errorf("seed-catalog command = %v", sc.get("command"))
	}
	// Short-SHA tag: image tag equals --set image.tag.
	docsTagged, _ := render(t, "prod", "--set", "image.tag=abc1234")
	if img := container(t, find(docsTagged, "Deployment", "gateway")).str("image"); img != "ghcr.io/poorcode/sass-platform/gateway:abc1234" {
		t.Errorf("gateway image = %q, want ghcr.io/poorcode/sass-platform/gateway:abc1234", img)
	}
	if img := container(t, find(docsTagged, "Deployment", "console-api")).str("image"); img != "ghcr.io/poorcode/sass-platform/console-api:abc1234" {
		t.Errorf("console-api image = %q", img)
	}
	if img := container(t, find(docsTagged, "Deployment", "web")).str("image"); img != "ghcr.io/poorcode/sass-platform/web:abc1234" {
		t.Errorf("web image = %q", img)
	}

	// Canary disabled by default.
	if find(docs, "Deployment", "gateway-canary") != nil {
		t.Error("gateway-canary must be disabled by default")
	}
	// Canary enabled: Deployment + Service, CANARY_MODE=true, stable gateway
	// targets the canary Service, new image tag.
	cdocs, craw := render(t, "prod", "--set", "canary.enabled=true", "--set", "canary.image.tag=def5678")
	canary := find(cdocs, "Deployment", "gateway-canary")
	if canary == nil {
		t.Fatal("canary.enabled=true did not render gateway-canary Deployment")
	}
	cc := container(t, canary)
	if v, _ := envValue(cc, "CANARY_MODE"); v != "true" {
		t.Errorf("gateway-canary CANARY_MODE = %q, want true", v)
	}
	if img := cc.str("image"); img != "ghcr.io/poorcode/sass-platform/gateway:def5678" {
		t.Errorf("gateway-canary image = %q, want .../gateway:def5678", img)
	}
	if find(cdocs, "Service", "gateway-canary") == nil {
		t.Error("missing gateway-canary Service")
	}
	// Review A18: gateway-canary is selected by its own NetworkPolicy (ingress
	// from the stable gateway only) so the canary pod is not left unrestricted.
	canaryNP := find(cdocs, "NetworkPolicy", "gateway-canary")
	if canaryNP == nil {
		t.Fatal("missing NetworkPolicy gateway-canary when canary.enabled=true")
	}
	canaryIng, _ := json.Marshal(canaryNP.get("spec", "ingress"))
	if !strings.Contains(string(canaryIng), `app.kubernetes.io/component":"gateway"`) || strings.Contains(string(canaryIng), "sass-platform-gw") {
		t.Errorf("gateway-canary NetworkPolicy ingress = %s, want stable gateway pods only", canaryIng)
	}
	if find(docs, "NetworkPolicy", "gateway-canary") != nil {
		t.Error("gateway-canary NetworkPolicy must not render when canary.enabled=false")
	}
	gwEnv, _ := envValue(container(t, find(cdocs, "Deployment", "gateway")), "CANARY_GATEWAY_ENDPOINTS")
	if !strings.Contains(gwEnv, "http://gateway-canary:8080") {
		t.Errorf("stable gateway CANARY_GATEWAY_ENDPOINTS = %q under canary.enabled, want http://gateway-canary:8080", gwEnv)
	}
	_ = craw
}

// deployment.md §3.2: the SOPS templates carry the full secret inventory and
// only placeholders; the monitoring rules all carry runbook_url; dashboards
// are valid JSON.
func TestSecretsAndMonitoringInvariants(t *testing.T) {
	required := []string{
		"secrets.data.DATABASE_URL", "secrets.data.REDIS_ADDR", "secrets.data.REDIS_PASSWORD",
		"secrets.data.X-Platform-Service-Token", "secrets.data.SESSION_SECRET",
		"secrets.data.OPS_SESSION_SECRET", "monitoring.data.ALERTMANAGER_WEBHOOK",
		"tls.data.TLS_CERT", "tls.data.TLS_KEY",
	}
	for _, env := range []string{"staging", "prod"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "deploy", "secrets", env+".enc.yaml"))
		if err != nil {
			t.Fatalf("read %s secrets template: %v", env, err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(raw, &m); err != nil {
			t.Fatalf("parse %s.enc.yaml: %v", env, err)
		}
		d := doc(m)
		for _, path := range required {
			parts := strings.Split(path, ".")
			if d.get(parts...) == nil {
				t.Errorf("%s.enc.yaml missing %s", env, path)
			}
		}
		// No real-looking secrets: values are placeholders or empty.
		for _, path := range []string{"secrets.data.DATABASE_URL", "secrets.data.X-Platform-Service-Token", "secrets.data.SESSION_SECRET", "secrets.data.OPS_SESSION_SECRET", "monitoring.data.ALERTMANAGER_WEBHOOK"} {
			parts := strings.Split(path, ".")
			v := d.str(parts...)
			if v != "" && !strings.Contains(v, "REPLACE_ME") {
				t.Errorf("%s.enc.yaml %s = %q, want a REPLACE_ME placeholder", env, path, v)
			}
		}
	}

	// Monitoring: every alert carries runbook_url; alertmanager substitutes
	// the SOPS webhook placeholder.
	rulesRaw, err := os.ReadFile(filepath.Join(repoRoot, "deploy", "monitoring", "prometheus-rules.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cm map[string]any
	if err := yaml.Unmarshal(rulesRaw, &cm); err != nil {
		t.Fatalf("prometheus-rules.yaml: %v", err)
	}
	embedded := doc(cm).str("data", "sass-platform.rules.yaml")
	var rules struct {
		Groups []struct {
			Rules []struct {
				Alert       string            `yaml:"alert"`
				Expr        string            `yaml:"expr"`
				For         string            `yaml:"for"`
				Annotations map[string]string `yaml:"annotations"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal([]byte(embedded), &rules); err != nil {
		t.Fatalf("embedded rules: %v", err)
	}
	alerts := map[string]bool{}
	for _, g := range rules.Groups {
		for _, r := range g.Rules {
			alerts[r.Alert] = true
			if r.Annotations["runbook_url"] == "" {
				t.Errorf("alert %s missing runbook_url annotation", r.Alert)
			}
			if r.Expr == "" || r.For == "" {
				t.Errorf("alert %s missing expr/for", r.Alert)
			}
		}
	}
	// observability.md §4 thresholds table: every signal has an alert.
	for _, want := range []string{
		"GatewayHigh5xxRate", "GatewayHighP95Latency", "GatewayHighTTFTP95", "RouterCircuitBreakerOpen",
		"GatewayRateLimitSpike", "GatewayRateLimitFailOpen", "MeteringConsumerLag", "MeteringDeadLetterNonEmpty", "MeteringXADDFailures",
		"MeteringSpoolFiles", "MeteringReconciliationDiff", "DependencyUnavailable", "ConsoleLoginFailureSpike",
	} {
		if !alerts[want] {
			t.Errorf("missing alert rule %s", want)
		}
	}
	amRaw, err := os.ReadFile(filepath.Join(repoRoot, "deploy", "monitoring", "alertmanager.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(amRaw), "ALERTMANAGER_WEBHOOK") {
		t.Error("alertmanager.yaml must reference the ${ALERTMANAGER_WEBHOOK} SOPS placeholder")
	}
	dashboards, _ := filepath.Glob(filepath.Join(repoRoot, "deploy", "monitoring", "grafana", "*.json"))
	if len(dashboards) != 4 {
		t.Errorf("Grafana dashboards = %d, want 4 (data plane/metering/control plane/infra)", len(dashboards))
	}
	for _, f := range dashboards {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal(b, &d); err != nil {
			t.Errorf("%s is not valid JSON: %v", filepath.Base(f), err)
		}
		if ps, _ := d["panels"].([]any); len(ps) == 0 {
			t.Errorf("%s has no panels", filepath.Base(f))
		}
	}
	for _, f := range []string{"otel-collector.yaml", "tempo.yaml", "prometheus-scrape.yaml"} {
		b, err := os.ReadFile(filepath.Join(repoRoot, "deploy", "monitoring", f))
		if err != nil {
			t.Fatalf("missing deploy/monitoring/%s: %v", f, err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(b, &m); err != nil {
			t.Errorf("%s invalid YAML: %v", f, err)
		}
	}
}

// deployment.md §6.1 + §6.2: the release workflow builds the 5 GHCR images
// with short-SHA tags, auto-deploys staging after backend+web CI pass, and
// promotes the same SHA to prod via workflow_dispatch with the prod GitHub
// Environment (required reviewers) without rebuilding; Dockerfiles exist.
func TestReleaseWorkflowInvariants(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf map[string]any
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("release.yml invalid YAML: %v", err)
	}
	d := doc(wf)
	// Triggers: workflow_run on backend + web, and workflow_dispatch.
	on := d.obj("on")
	if on == nil {
		on = d.obj("true") // yaml.v3 parses bare `on` as bool key "true"
	}
	if on == nil {
		t.Fatalf("release.yml has no triggers: %v", sortedKeys(wf))
	}
	wrun := on.get("workflow_run")
	if wrun == nil {
		t.Fatal("release.yml missing workflow_run trigger")
	}
	wrunRaw, _ := json.Marshal(wrun)
	for _, name := range []string{"backend", "web"} {
		if !strings.Contains(string(wrunRaw), name) {
			t.Errorf("workflow_run must wait for %s CI: %s", name, wrunRaw)
		}
	}
	wd := on.get("workflow_dispatch")
	if wd == nil {
		t.Fatal("release.yml missing workflow_dispatch trigger (prod promotion)")
	}
	wdRaw, _ := json.Marshal(wd)
	if !strings.Contains(string(wdRaw), "prod") {
		t.Errorf("workflow_dispatch must offer the prod environment: %s", wdRaw)
	}

	s := string(raw)
	for _, svc := range []string{"gateway", "console-api", "usage", "ops-api", "web"} {
		if !strings.Contains(s, "SERVICE="+svc) && !strings.Contains(s, "IMAGE_NAMESPACE} }}/"+svc) && !strings.Contains(s, "/"+svc+":${{ steps.resolve.outputs.short_sha }}") {
			t.Errorf("release.yml does not build/push image %s with a short-SHA tag", svc)
		}
	}
	for _, needle := range []string{
		"ghcr.io", "IMAGE_NAMESPACE: poorcode/sass-platform",
		"short_sha", ":staging", ":latest",
		"environment: ${{ inputs.environment }}",
		"helm upgrade --install",
		"--set image.tag=",
		"sops -d deploy/secrets/",
		"helm rollback",
		"rollout status deployment/gateway",
		"secrets.STAGING_KUBECONFIG", "secrets.PROD_KUBECONFIG",
		"secrets.STAGING_AGE_KEY", "secrets.PROD_AGE_KEY",
		"packages/container",
	} {
		if !strings.Contains(s, needle) {
			t.Errorf("release.yml missing %q", needle)
		}
	}
	// The prod promotion job must not build images (same-SHA promotion, no rebuild).
	jobs, _ := wf["jobs"].(map[string]any)
	manual, _ := jobs["deploy-manual"].(map[string]any)
	manualRaw, _ := json.Marshal(manual)
	if strings.Contains(string(manualRaw), "build-push-action") {
		t.Error("deploy-manual must promote the existing SHA images without rebuilding")
	}
	if !strings.Contains(string(manualRaw), "environment") {
		t.Error("deploy-manual must be gated by a GitHub Environment (prod required reviewers)")
	}

	// Dockerfiles for the 5 images: one multi-service Dockerfile + web.
	df, err := os.ReadFile(filepath.Join(repoRoot, "backend", "Dockerfile"))
	if err != nil {
		t.Fatalf("missing backend/Dockerfile: %v", err)
	}
	for _, needle := range []string{"SERVICE=gateway", "go build", "console-api|usage)", "ops-api)", "cmd/migrate", "cmd/opsctl", "configs/", "postgresql17-client"} {
		if !strings.Contains(string(df), needle) {
			t.Errorf("backend/Dockerfile missing %q", needle)
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "web", "Dockerfile")); err != nil {
		t.Errorf("missing web/Dockerfile: %v", err)
	}
	// The build stage runs `COPY backend/ ./` then copies the service config
	// from the build context: the source must be <service>/etc/<service>.yaml
	// (the etc file lives under each service directory, not backend/etc/).
	// The Helm chart runs the binaries with -f /app/etc/<service>.yaml.
	const cfgCopy = "cp \"${SERVICE}/etc/${SERVICE}.yaml\" \"/out/etc/${SERVICE}.yaml\""
	if !strings.Contains(string(df), cfgCopy) {
		t.Errorf("backend/Dockerfile must copy the config from ${SERVICE}/etc/${SERVICE}.yaml to /out/etc/")
	}
	for _, svc := range []string{"gateway", "console-api", "usage", "ops-api"} {
		cfg := filepath.Join(repoRoot, "backend", svc, "etc", svc+".yaml")
		if _, err := os.Stat(cfg); err != nil {
			t.Errorf("missing config for %s: %v", svc, err)
		}
	}
	// The staging gate must tolerate workflow_run firing for one workflow
	// before the other has completed (wait loop), and must not double-deploy:
	// it only runs for the `web` workflow's completion.
	if !strings.Contains(s, "github.event.workflow_run.name == 'web'") {
		t.Error("release.yml staging job must trigger once per SHA (on the web workflow_run)")
	}
	if !strings.Contains(s, "deadline=") {
		t.Error("release.yml CI gate must wait for both backend and web CI to complete")
	}
	// poorCode is a GitHub user, not an organization: the GHCR package check
	// must use the user-scoped endpoint and the package name without the
	// owner prefix.
	if !strings.Contains(s, "/users/poorCode/packages/container/") || strings.Contains(s, "/orgs/poorcode/packages/") {
		t.Error("release.yml GHCR check must use the user-scoped packages endpoint for poorCode")
	}
}
