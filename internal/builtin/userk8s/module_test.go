package userk8smod

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	goeventloop "github.com/joeycumines/go-eventloop"
	"github.com/joeycumines/goja"
	gojaeventloop "github.com/joeycumines/goja-eventloop"
)

// renderedProfile is the fixture the module tests load.
const renderedProfile = "../../userk8s/testdata/rendered-personal-profile.yaml"

type failingRunner struct{}

func (failingRunner) Run(context.Context, []string, time.Duration) (string, error) {
	return "", errors.New("test runner never resolves")
}

// newRuntime builds the module against a live event loop.
func newRuntime(t *testing.T, options Options) (*goja.Runtime, func(string) (goja.Value, error)) {
	t.Helper()
	loop, err := goeventloop.New()
	if err != nil {
		t.Fatalf("event loop: %v", err)
	}
	vm := goja.New()
	adapter, err := gojaeventloop.New(loop, vm)
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if err := adapter.Bind(); err != nil {
		t.Fatalf("adapter bind: %v", err)
	}
	module := vm.NewObject()
	exports := vm.NewObject()
	if err := module.Set("exports", exports); err != nil {
		t.Fatalf("setting module exports: %v", err)
	}
	Require(context.Background(), options, adapter)(vm, module)
	if err := vm.Set("userk8s", exports); err != nil {
		t.Fatalf("exposing the module: %v", err)
	}

	resultCh := make(chan goja.Value, 1)
	errCh := make(chan error, 1)
	if err := vm.Set("__collect", func(call goja.FunctionCall) goja.Value {
		resultCh <- call.Argument(0)
		return goja.Undefined()
	}); err != nil {
		t.Fatalf("wiring __collect: %v", err)
	}
	if err := vm.Set("__collectErr", func(call goja.FunctionCall) goja.Value {
		errCh <- errors.New(call.Argument(0).String())
		return goja.Undefined()
	}); err != nil {
		t.Fatalf("wiring __collectErr: %v", err)
	}

	runDone := make(chan error, 1)
	go func() { runDone <- loop.Run(context.Background()) }()
	t.Cleanup(func() {
		_ = loop.Shutdown(context.Background())
		select {
		case <-runDone:
		case <-time.After(5 * time.Second):
		}
	})

	runAsync := func(body string) (goja.Value, error) {
		t.Helper()
		// The runtime belongs to the event loop. Submitting the script keeps
		// every goja touch on the loop goroutine; running it from the test
		// goroutine races the loop's own execution of pending jobs.
		runErr := make(chan error, 1)
		if err := loop.Submit(func() {
			_, err := vm.RunString("(async () => {" + body + "})().catch(e => __collectErr(String(e && e.code ? e.code + \": \" + e.message : e)))")
			runErr <- err
		}); err != nil {
			return goja.Undefined(), err
		}
		select {
		case err := <-runErr:
			if err != nil {
				return goja.Undefined(), err
			}
		case <-time.After(10 * time.Second):
			// A wedged loop must report like the result wait below, not hang
			// until the package timeout.
			return goja.Undefined(), errors.New("timeout submitting script to event loop")
		}
		select {
		case val := <-resultCh:
			return val, nil
		case err := <-errCh:
			return goja.Undefined(), err
		case <-time.After(10 * time.Second):
			return goja.Undefined(), errors.New("timeout waiting for async result")
		}
	}
	return vm, runAsync
}

func TestModuleLoadsCatalogFromArtifacts(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	value, err := runAsync(`
		const loaded = await userk8s.load();
		__collect(({
			source: loaded.source,
			countsOk: loaded.providers.length === 16 && loaded.models.length === 172
				&& loaded.servings.length === 239 && loaded.accesses.length === 15
				&& loaded.routes.length === 14 && loaded.selections.length === 1
				&& loaded.tools.length === 9 && loaded.secretsPresent === 13,
			namesOk: loaded.providers[0].name.length > 0 && loaded.providers[0].displayName.length > 0
				&& loaded.tools[0].name.length > 0 && loaded.tools[0].budgetProfile.length > 0,
			schemesOk: loaded.accesses.every(function (access) {
				return typeof access.protocol === "string" && access.protocol.length > 0
					&& access.scheme === undefined && access.requiredEnv === undefined;
			}),
			registryOk: loaded.servings.some(function (serving) { return serving.registryName === "glm-5.3:dev:electronhub"; }),
			noSecretMaterial: loaded.accesses.every(function (access) {
				return access.value === undefined && access.credentials === undefined;
			})
		}))
	`)
	if err != nil {
		t.Fatalf("load(): %v", err)
	}
	got := value.Export().(map[string]any)
	for _, want := range []struct {
		key  string
		want any
	}{
		{"source", "files"},
		{"countsOk", true},
		{"namesOk", true},
		{"schemesOk", true},
		{"registryOk", true},
		{"noSecretMaterial", true},
	} {
		if got[want.key] != want.want {
			t.Errorf("load().%s: got %v, want %v", want.key, got[want.key], want.want)
		}
	}
}

func TestModuleProjectsSelection(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	value, err := runAsync(`
		const pending = userk8s.project("claude", "electronhub", "glm-5-3-electronhub-dev");
		const isPromise = typeof pending.then === "function";
		const projection = await pending;
		__collect(({
			isPromise: isPromise,
			providerSlug: projection.providerSlug,
			modelSlug: projection.modelSlug,
			budgetProfile: projection.budgetProfile,
			numbersOk: projection.settings.context_window === 260000
				&& projection.settings.max_output_tokens === 16384
				&& projection.settings.reasoning.supported === true
		}))
	`)
	if err != nil {
		t.Fatalf("project(): %v", err)
	}
	got := value.Export().(map[string]any)
	for _, want := range []struct {
		key  string
		want any
	}{
		{"isPromise", true},
		{"providerSlug", "electronhub"},
		{"modelSlug", "glm-5.3:dev:electronhub"},
		{"budgetProfile", "claude-margin"},
		{"numbersOk", true},
	} {
		if got[want.key] != want.want {
			t.Errorf("project().%s: got %v, want %v", want.key, got[want.key], want.want)
		}
	}
}

func TestModuleResolveCredentialRejectsTypedCode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	vm, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}, Runner: failingRunner{}})
	_ = vm
	// With no resolvable credentials the resolution is missingCredentials;
	// the async contract rejects with the typed code and preserves the
	// documented status and slot-naming reason — never resolver output.
	_, err := runAsync(`
		await userk8s.resolveCredential("bind-electronhub");
		__collect("UNEXPECTED-RESOLVE");
	`)
	if err == nil {
		t.Fatal("resolveCredential with failing runner: want a rejection")
	}
	if !strings.Contains(err.Error(), "credential-unresolved") {
		t.Errorf("rejection = %v, want the credential-unresolved code", err)
	}
	if strings.Contains(err.Error(), "test runner never resolves") {
		t.Errorf("rejection leaked raw resolver error text: %v", err)
	}
}

// failingOnceRunner fails every resolver execution.
type failingOnceRunner struct{}

const rawResolverSecret = "resolver-stdout: token=hunter2 env=AWS_SESSION_TOKEN=..."

func (failingOnceRunner) Run(context.Context, []string, time.Duration) (string, error) {
	return "", errors.New(rawResolverSecret)
}

// TestModuleResolveCredentialRedactsResolverFailure checks redaction.
func TestModuleResolveCredentialRedactsResolverFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}, Runner: failingOnceRunner{}})
	_, err := runAsync(`
		await userk8s.resolveCredential("bind-electronhub");
		__collect("UNEXPECTED-RESOLVE");
	`)
	if err == nil {
		t.Fatal("resolveCredential with failing resolver: want a rejection")
	}
	if !strings.Contains(err.Error(), "credential-unresolved") {
		t.Errorf("rejection = %v, want the credential-unresolved code", err)
	}
	if strings.Contains(err.Error(), rawResolverSecret) {
		t.Errorf("rejection leaked raw resolver output: %v", err)
	}
}

func TestModuleBackendStatus(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	value, err := runAsync(`
		const pending = userk8s.backendStatus();
		const isPromise = typeof pending.then === "function";
		const status = await pending;
		__collect(({
			isPromise: isPromise,
			source: status.source,
			ok: status.providers === 16 && status.models === 172 && status.servings === 239 && status.selections === 1 && status.bindings === 13 && status.artifacts.length === 1
		}))
	`)
	if err != nil {
		t.Fatalf("backendStatus(): %v", err)
	}
	got := value.Export().(map[string]any)
	if got["isPromise"] != true || got["source"] != "files" || got["ok"] != true {
		t.Errorf("backendStatus(): got %v", got)
	}
}

func TestModuleResolveCredentialRequiresReference(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	_, err := runAsync(`
		try {
			await userk8s.resolveCredential("");
			__collectErr("empty reference resolved unexpectedly");
			return;
		} catch (e) {
			if (!(e instanceof TypeError)) { __collectErr("empty reference: want TypeError, got " + e); return; }
		}
		try {
			await userk8s.project("claude", "electronhub", "");
			__collectErr("empty model projected unexpectedly");
			return;
		} catch (e) {
			if (!(e instanceof TypeError)) { __collectErr("empty model: want TypeError, got " + e); return; }
		}
		try {
			await userk8s.resolveCredential("no-such-binding");
			__collectErr("unknown access resolved unexpectedly");
			return;
		} catch (e) {
			if (!e.code || (e.code !== "binding-not-found" && e.code !== "credential-unresolved")) {
				__collectErr("unknown access: want a typed code, got " + (e.code || e));
				return;
			}
		}
		__collect("ALL-REJECTIONS-OK");
	`)
	if err != nil {
		t.Fatalf("rejection surface: %v", err)
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

func TestModuleProjectsReconciledSlug(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	value, err := runAsync(`
		const projection = await userk8s.project("opencode", "electronhub", "glm-5-3-electronhub-dev");
		__collect(({
			providerSlug: projection.providerSlug,
			modelSlug: projection.modelSlug,
			modelId: projection.modelId,
			budgetProfile: projection.budgetProfile,
			settingsOk: projection.settings.context_window === 260000 && projection.settings.max_output_tokens === 16384
		}))
	`)
	if err != nil {
		t.Fatalf("project(): %v", err)
	}
	got := value.Export().(map[string]any)
	for _, want := range []struct {
		key  string
		want any
	}{
		{"providerSlug", "electronhub"},
		{"modelSlug", "glm_5_3_dev_electronhub"},
		{"modelId", "glm-5.3:dev:electronhub"},
		{"budgetProfile", "sdk-limits"},
		{"settingsOk", true},
	} {
		if got[want.key] != want.want {
			t.Errorf("project().%s: got %v, want %v", want.key, got[want.key], want.want)
		}
	}
}

type resolvingRunner struct{}

func (resolvingRunner) Run(context.Context, []string, time.Duration) (string, error) {
	return "resolved-bearer-value", nil
}

func TestModuleResolvesBearerCredentialThroughJS(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	vm, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}, Runner: resolvingRunner{}})
	_ = vm
	value, err := runAsync(`
		const resolution = await userk8s.resolveCredential("bind-electronhub");
		const credential = (resolution.credentials || [])[0];
		__collect(({
			status: resolution.status,
			envVar: credential && credential.envVar,
			valuePresent: !!credential && credential.value.length > 0,
			provenanceOk: !!credential && credential.provenance.indexOf("command:") === 0
		}))`)
	_ = value
	if err != nil {
		t.Fatalf("resolveCredential(): %v", err)
	}
	got := value.Export().(map[string]any)
	if got["status"] != "resolved" {
		t.Fatalf("resolveCredential().status: got %v, want resolved", got["status"])
	}
	if got["envVar"] != "ELECTRONHUB_API_KEY" {
		t.Errorf("resolveCredential().credentials[0].envVar: got %v, want ELECTRONHUB_API_KEY", got["envVar"])
	}
	if got["valuePresent"] != true || got["provenanceOk"] != true {
		t.Errorf("resolveCredential(): got %v", got)
	}
}

func TestModuleRejectsUnserviceableSources(t *testing.T) {
	for _, test := range []struct {
		name    string
		options Options
	}{
		{name: "unknown source", options: Options{Source: "bogus", Artifacts: []string{renderedProfile}}},
		{name: "cluster without a backend", options: Options{Source: SourceCluster, Artifacts: []string{renderedProfile}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			operations := []struct {
				name string
				call string
			}{
				{name: "load", call: "userk8s.load()"},
				{name: "project", call: `userk8s.project("claude", "electronhub", "glm-5.3:dev")`},
				{name: "backendStatus", call: "userk8s.backendStatus()"},
			}
			for _, operation := range operations {
				if test.name != "unknown source" && operation.name != "load" {
					continue
				}
				t.Run(operation.name, func(t *testing.T) {
					_, runAsync := newRuntime(t, test.options)
					value, err := runAsync(`
						try {
							await ` + operation.call + `;
							__collectErr("catalog operation unexpectedly succeeded");
						} catch (e) {
							if (e.code !== "catalog-not-found") {
								__collectErr("catalog operation: want catalog-not-found, got " + (e.code || e));
							} else {
								__collect("REJECTION-OK");
							}
						}
					`)
					if err != nil {
						t.Fatalf("catalog operation: %v", err)
					}
					if got := value.String(); got != "REJECTION-OK" {
						t.Errorf("catalog operation result = %q, want REJECTION-OK", got)
					}
				})
			}
		})
	}
}

// slowRunner delays before answering.
type slowRunner struct{}

func (slowRunner) Run(ctx context.Context, _ []string, _ time.Duration) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(2 * time.Second):
		return "slow-value", nil
	}
}

// TestModuleResolveCredentialAbortsOnSignal checks abort.
func TestModuleResolveCredentialAbortsOnSignal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	vm, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}, Runner: slowRunner{}})
	_ = vm
	start := time.Now()
	_, err := runAsync(`
		const controller = new AbortController();
		const pending = userk8s.resolveCredential("bind-electronhub", controller.signal);
		controller.abort();
		try {
			await pending;
			__collectErr("UNEXPECTED-RESOLVE");
		} catch (e) {
			if (!e.code || (e.code !== "ABORT_ERR" && e.name !== "AbortError")) {
				__collectErr("want an AbortError / ABORT_ERR, got " + (e.code || e.name || e));
				return;
			}
			__collect("ABORTED-OK");
		}
	`)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("aborted resolveCredential: %v", err)
	}
	if elapsed >= 2*time.Second {
		t.Errorf("abort took %v; the resolver was not cancelled by the signal", elapsed)
	}
}

// TestModuleLoadIsAsync checks load() is async.
func TestModuleLoadIsAsync(t *testing.T) {
	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{renderedProfile}})
	value, err := runAsync(`
		const pending = userk8s.load();
		const isPromise = typeof pending.then === "function";
		const loaded = await pending;
		__collect({ isPromise: isPromise, source: loaded.source, providers: loaded.providers.length });
	`)
	if err != nil {
		t.Fatalf("load(): %v", err)
	}
	got := value.Export().(map[string]any)
	if got["isPromise"] != true {
		t.Errorf("load() isPromise: got %v, want true", got["isPromise"])
	}
	if got["source"] != "files" {
		t.Errorf("load() source: got %v, want files", got["source"])
	}
}

// TestModuleExposesAccessAnnotationsAndLabels checks annotations/labels pass-through.
func TestModuleExposesAccessAnnotationsAndLabels(t *testing.T) {
	document := `apiVersion: one-shot-man/v1alpha1
kind: ModelProvider
metadata:
  name: vendor
spec:
  display_name: Vendor
---
apiVersion: one-shot-man/v1alpha1
kind: ModelAccess
metadata:
  name: vendor-shaper
  labels:
    one-shot-man/provider: vendor
  annotations:
    one-shot-man/registry-name: vendor:shaper
    one-shot-man/shaper-args: '["-opencode=true", "-native-route=chat@/v1/chat/completions"]'
    example.com/owner: platform
spec:
  provider: vendor
  protocol: chat
`
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("writing catalog: %v", err)
	}

	_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{path}})
	value, err := runAsync(`
		const loaded = await userk8s.load();
		const access = loaded.accesses[0];
		__collect({
			registryPromoted: access.registryName,
			shaperArgs: access.annotations["one-shot-man/shaper-args"],
			foreignKept: access.annotations["example.com/owner"],
			registryStillVerbatim: access.annotations["one-shot-man/registry-name"],
			labelStillSeparate: access.labels["one-shot-man/provider"],
			argsAreAString: typeof access.annotations["one-shot-man/shaper-args"] === "string"
		})
	`)
	if err != nil {
		t.Fatalf("load(): %v", err)
	}
	got := value.Export().(map[string]any)
	const wantArgs = `["-opencode=true", "-native-route=chat@/v1/chat/completions"]`
	for _, want := range []struct {
		key  string
		want any
	}{
		// The engine-owned key keeps its dedicated first-class field...
		{"registryPromoted", "vendor:shaper"},
		// ...is ALSO still present verbatim, so a consumer never has to know
		// which annotations were promoted to fields.
		{"registryStillVerbatim", "vendor:shaper"},
		{"shaperArgs", wantArgs},
		{"foreignKept", "platform"},
		{"labelStillSeparate", "vendor"},
		// An annotation is a string by construction: k8s annotations are
		// map[string]string. A consumer that wants structure parses it, and
		// the module must not pre-parse on its behalf.
		{"argsAreAString", true},
	} {
		if got[want.key] != want.want {
			t.Errorf("access.%s: got %#v, want %#v", want.key, got[want.key], want.want)
		}
	}
}

// TestModuleLoadProjectsShaperNativeTruncateEnums proves the typed
// native_truncate_enums spec field reaches the JS-facing projection the
// gateway consumes: true projects as true, explicit false as false, and
// absent as absent (the gateway must distinguish explicit false from unset).
// TestModuleLoadProjectsServingDialect proves the serving dialect
// annotation reaches the JS-facing projection: an annotated serving
// projects its dialect, an unannotated one projects empty (access governs).
func TestModuleLoadProjectsServingDialect(t *testing.T) {
	docFor := func(name string, dialectAnno string) string {
		anno := ""
		if dialectAnno != "" {
			anno = "\n  annotations:\n    one-shot-man/dialect: " + dialectAnno
		}
		return `apiVersion: one-shot-man/v1alpha1
kind: ModelProvider
metadata:
  name: vendor
spec:
  display_name: Vendor
---
apiVersion: one-shot-man/v1alpha1
kind: Model
metadata:
  name: vendor-model
spec:
  provider: vendor
  provider_model_id: vendor-model
  canonical_id: vendor-model
  display_name: Vendor Model
  context_window: 1000
  max_output_tokens: 100
  input_modalities:
  - text
  output_modalities:
  - text
  tool_call: true
---
apiVersion: one-shot-man/v1alpha1
kind: ModelServing
metadata:
  name: vendor-model-vendor` + anno + `
spec:
  model: vendor-model
  provider: vendor
  provider_model_id: vendor-model
  priority: 10
---
apiVersion: one-shot-man/v1alpha1
kind: ModelAccess
metadata:
  name: vendor-shaper
  labels:
    one-shot-man/provider: vendor
spec:
  provider: vendor
  protocol: chat
---
apiVersion: one-shot-man/v1alpha1
kind: ModelRoute
metadata:
  name: ` + name + `
spec:
  access: vendor-shaper
  offers:
  - serving: vendor-model-vendor
  surfaces:
  - chat
  endpoints:
    chat: http://127.0.0.1:11239/vendor/v1
  naming: served
  transport:
    kind: shaper
    upstream: https://api.vendor.example.com
    shaper:
      concurrency: 1
`
	}
	cases := []struct {
		name, anno, key string
		want            any
	}{
		{"responsesRoute", "responses", "isResponses", true},
		{"plainRoute", "", "isEmpty", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "catalog.yaml")
			if err := os.WriteFile(path, []byte(docFor(tc.name, tc.anno)), 0o600); err != nil {
				t.Fatalf("writing catalog: %v", err)
			}
			_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{path}})
			value, err := runAsync(`
				const loaded = await userk8s.load();
				const serving = (loaded.servings || []).find(function (s) { return s.name === "vendor-model-vendor"; });
				__collect({
					isResponses: !!serving && serving.dialect === "responses",
					isEmpty: !!serving && serving.dialect === undefined
				})
			`)
			if err != nil {
				t.Fatalf("load(): %v", err)
			}
			got := value.Export().(map[string]any)
			if got[tc.key] != tc.want {
				t.Errorf("%s: got %#v, want %#v (all: %#v)", tc.key, got[tc.key], tc.want, got)
			}
		})
	}
}

func TestModuleLoadProjectsShaperNativeTruncateEnums(t *testing.T) {
	docFor := func(name string, shaperExtra string) string {
		return `apiVersion: one-shot-man/v1alpha1
kind: ModelProvider
metadata:
  name: vendor
spec:
  display_name: Vendor
---
apiVersion: one-shot-man/v1alpha1
kind: Model
metadata:
  name: vendor-model
spec:
  provider: vendor
  provider_model_id: vendor-model
  canonical_id: vendor-model
  display_name: Vendor Model
  context_window: 1000
  max_output_tokens: 100
  input_modalities:
  - text
  output_modalities:
  - text
  tool_call: true
---
apiVersion: one-shot-man/v1alpha1
kind: ModelServing
metadata:
  name: vendor-model-vendor
spec:
  model: vendor-model
  provider: vendor
  provider_model_id: vendor-model
  priority: 10
---
apiVersion: one-shot-man/v1alpha1
kind: ModelAccess
metadata:
  name: vendor-shaper
  labels:
    one-shot-man/provider: vendor
spec:
  provider: vendor
  protocol: chat
---
apiVersion: one-shot-man/v1alpha1
kind: ModelRoute
metadata:
  name: ` + name + `
spec:
  access: vendor-shaper
  offers:
  - serving: vendor-model-vendor
  surfaces:
  - chat
  endpoints:
    chat: http://127.0.0.1:11239/vendor/v1
  naming: served
  transport:
    kind: shaper
    upstream: https://api.vendor.example.com
    shaper:
      concurrency: 1` + shaperExtra + `
`
	}
	for _, field := range []struct {
		name    string
		jsField string
	}{
		{"native_truncate_enums", "nativeTruncateEnums"},
		{"native_normalize_agent_context", "nativeNormalizeAgentContext"},
	} {
		t.Run(field.name, func(t *testing.T) {
			cases := []struct {
				name  string
				extra string
				key   string
				want  any
			}{
				{"trueRoute", fmt.Sprintf("\n      %s: true", field.name), "isTrue", true},
				{"falseRoute", fmt.Sprintf("\n      %s: false", field.name), "isFalse", true},
				{"absentRoute", "", "isAbsent", true},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					path := filepath.Join(t.TempDir(), "catalog.yaml")
					if err := os.WriteFile(path, []byte(docFor(tc.name, tc.extra)), 0o600); err != nil {
						t.Fatalf("writing catalog: %v", err)
					}
					_, runAsync := newRuntime(t, Options{Source: SourceFiles, Artifacts: []string{path}})
					value, err := runAsync(`
						const loaded = await userk8s.load();
						const route = loaded.routes.find(function (r) { return r.name === "` + tc.name + `"; });
						const shaper = route && route.transport && route.transport.shaper;
						__collect({
							isTrue: !!shaper && shaper.` + field.jsField + ` === true,
							isFalse: !!shaper && shaper.` + field.jsField + ` === false,
							isAbsent: !!shaper && shaper.` + field.jsField + ` === undefined
						})
					`)
					if err != nil {
						t.Fatalf("load(): %v", err)
					}
					got := value.Export().(map[string]any)
					if got[tc.key] != tc.want {
						t.Errorf("%s: got %#v, want %#v (all: %#v)", tc.key, got[tc.key], tc.want, got)
					}
				})
			}
		})
	}
}
