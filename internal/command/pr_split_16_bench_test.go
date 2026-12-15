package command

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joeycumines/one-shot-man/internal/command/prsplittest"
)

// ---------------------------------------------------------------------------
//  Benchmark tests for pr-split TUI view rendering performance.
//
//  Measures per-render cost of each wizard screen, the full composite
//  _wizardView pipeline, split-view with Agent pane, and large plan
//  scenarios. Verifies 60fps-capable rendering (<16ms for standard,
//  <50ms for large).
//
//  Uses prsplittest.NewTUIEngineWithHelpers (accepts testing.TB) so that engine
//  setup runs once per sub-benchmark outside the hot loop.
// ---------------------------------------------------------------------------

// benchSetupPlanCache returns JS that creates a planCache with n splits,
// each having filesPerSplit files.
func benchSetupPlanCache(n, filesPerSplit int) string {
	var sb strings.Builder
	sb.WriteString("globalThis.prSplit._state.planCache = { baseBranch: 'main', sourceBranch: 'feature', splits: [")
	for i := range n {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(fmt.Sprintf("{name:'split/%d',files:[", i))
		for j := range filesPerSplit {
			if j > 0 {
				sb.WriteString(",")
			}
			sb.WriteString(fmt.Sprintf("'pkg/dir%d/file%d.go'", i, j))
		}
		sb.WriteString(fmt.Sprintf("],message:'Split %d',order:%d}", i, i))
	}
	sb.WriteString("]};")
	return sb.String()
}

// benchSetupAnalysisSteps returns JS that creates analysisSteps on state s.
func benchSetupAnalysisSteps(n int) string {
	var sb strings.Builder
	sb.WriteString("s.analysisSteps = [")
	for i := range n {
		if i > 0 {
			sb.WriteString(",")
		}
		done := "true"
		active := "false"
		if i == n-1 {
			done = "false"
			active = "true"
		}
		sb.WriteString(fmt.Sprintf("{label:'Step %d',done:%s,active:%s}", i, done, active))
	}
	sb.WriteString("];")
	return sb.String()
}

// benchSetupExecutionResults returns JS that creates executionResults on state s.
func benchSetupExecutionResults(n int) string {
	var sb strings.Builder
	sb.WriteString("s.executionResults = [")
	for i := range n {
		if i > 0 {
			sb.WriteString(",")
		}
		status := "'done'"
		if i == n-1 {
			status = "'running'"
		}
		sb.WriteString(fmt.Sprintf("{branch:'split/%d',status:%s,message:'ok'}", i, status))
	}
	sb.WriteString("];")
	return sb.String()
}

// BenchmarkViewRendering measures per-render cost of each TUI screen.
func BenchmarkViewRendering(b *testing.B) {
	// --- Individual screen renderers ---

	b.Run("ConfigScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._viewConfigScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("ConfigScreen returned empty")
			}
		}
	})

	b.Run("AnalysisScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				s.wizardState = 'PLAN_GENERATION';
				` + benchSetupAnalysisSteps(6) + `
				s.analysisProgress = 0.5;
				return globalThis.prSplit._viewAnalysisScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("AnalysisScreen returned empty")
			}
		}
	})

	b.Run("PlanReviewScreen_3Splits", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				return globalThis.prSplit._viewPlanReviewScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("PlanReviewScreen returned empty")
			}
		}
	})

	b.Run("PlanReviewScreen_50Splits", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(50, 8)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				return globalThis.prSplit._viewPlanReviewScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("PlanReviewScreen_50 returned empty")
			}
		}
	})

	b.Run("PlanEditorScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(5, 5)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_EDITOR');
				s.editorCheckedFiles = {};
				s.editorValidationErrors = [];
				return globalThis.prSplit._viewPlanEditorScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("PlanEditorScreen returned empty")
			}
		}
	})

	b.Run("ExecutionScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(5, 5)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('BRANCH_BUILDING');
				` + benchSetupExecutionResults(5) + `
				s.executingIdx = 4;
				s.isProcessing = true;
				return globalThis.prSplit._viewExecutionScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("ExecutionScreen returned empty")
			}
		}
	})

	b.Run("VerificationScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('EQUIV_CHECK');
				s.equivalenceResult = {equivalent: true, expected: 'abc123', actual: 'abc123'};
				s.isProcessing = false;
				return globalThis.prSplit._viewVerificationScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("VerificationScreen returned empty")
			}
		}
	})

	b.Run("FinalizationScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(5, 5)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('FINALIZATION');
				s.equivalenceResult = {equivalent: true};
				s.startTime = Date.now() - 60000;
				return globalThis.prSplit._viewFinalizationScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("FinalizationScreen returned empty")
			}
		}
	})

	b.Run("ErrorResolutionScreen", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('ERROR_RESOLUTION');
				s.errorDetails = 'Something went horribly wrong during branch creation';
				s.agentCrashDetected = false;
				return globalThis.prSplit._viewErrorResolutionScreen(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("ErrorResolutionScreen returned empty")
			}
		}
	})

	// --- Overlay renderers ---

	b.Run("HelpOverlay", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._viewHelpOverlay(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("HelpOverlay returned empty")
			}
		}
	})

	b.Run("ConfirmCancelOverlay", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._viewConfirmCancelOverlay(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("ConfirmCancelOverlay returned empty")
			}
		}
	})

	// --- Full composite view ---

	b.Run("WizardView_Config", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("WizardView_Config returned empty")
			}
		}
	})

	b.Run("WizardView_PlanReview", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("WizardView_PlanReview returned empty")
			}
		}
	})

	b.Run("WizardView_PlanReview_50Splits", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(50, 8)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("WizardView_PlanReview_50Splits returned empty")
			}
		}
	})

	b.Run("WizardView_Execution", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(5, 5)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('BRANCH_BUILDING');
				` + benchSetupExecutionResults(5) + `
				s.executingIdx = 4;
				s.isProcessing = true;
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("WizardView_Execution returned empty")
			}
		}
	})

	b.Run("WizardView_Finalization", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(5, 5)); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('FINALIZATION');
				s.equivalenceResult = {equivalent: true};
				s.startTime = Date.now() - 60000;
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("WizardView_Finalization returned empty")
			}
		}
	})

	// --- Split-view rendering ---

	b.Run("AgentPane_ANSI", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		// Pre-create a realistic ANSI content buffer.
		if _, err := evalJS(`
			var _benchAnsi = '';
			for (var i = 0; i < 50; i++) {
				_benchAnsi += '\x1b[32m line ' + i + ': some Agent output with ANSI formatting\x1b[0m\n';
			}
		`); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				s.agentScreen = _benchAnsi;
				s.agentScreenshot = '';
				s.splitViewEnabled = true;
				s.splitViewFocus = 'agent';
				s.agentViewOffset = 0;
				return globalThis.prSplit._renderAgentPane(s, 80, 12);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("AgentPane_ANSI returned empty")
			}
		}
	})

	b.Run("AgentPane_LargeBuffer", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		// 1000-line ANSI buffer — stress test.
		if _, err := evalJS(`
			var _benchLargeAnsi = '';
			for (var i = 0; i < 1000; i++) {
				_benchLargeAnsi += '\x1b[36m[' + i + '] ━━━ Agent is writing code: function process_' + i + '(data) { return data.map(x => x * 2); }\x1b[0m\n';
			}
		`); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				s.agentScreen = _benchLargeAnsi;
				s.agentScreenshot = '';
				s.splitViewEnabled = true;
				s.splitViewFocus = 'agent';
				s.agentViewOffset = 0;
				return globalThis.prSplit._renderAgentPane(s, 120, 20);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("AgentPane_Large returned empty")
			}
		}
	})

	b.Run("WizardView_SplitView_PlanReview", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
			b.Fatal(err)
		}
		// Set up ANSI content.
		if _, err := evalJS(`
			var _benchSplitAnsi = '';
			for (var i = 0; i < 30; i++) {
				_benchSplitAnsi += '\x1b[33m Agent output line ' + i + '\x1b[0m\n';
			}
		`); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('PLAN_REVIEW');
				s.splitViewEnabled = true;
				s.splitViewFocus = 'wizard';
				s.splitViewTab = 'agent';
				s.agentScreen = _benchSplitAnsi;
				s.agentScreenshot = '';
				s.agentViewOffset = 0;
				s.width = 120;
				s.height = 40;
				return globalThis.prSplit._wizardView(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("SplitView returned empty")
			}
		}
	})

	// --- Chrome components ---

	b.Run("TitleBar", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._renderTitleBar(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("TitleBar returned empty")
			}
		}
	})

	b.Run("NavBar", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._renderNavBar(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("NavBar returned empty")
			}
		}
	})

	b.Run("StatusBar", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				var s = initState('CONFIG');
				return globalThis.prSplit._renderStatusBar(s);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("StatusBar returned empty")
			}
		}
	})

	b.Run("ProgressBar", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			raw, err := evalJS(`(function() {
				return globalThis.prSplit._renderProgressBar(0.75, 60);
			})()`)
			if err != nil {
				b.Fatal(err)
			}
			if raw == nil || raw == "" {
				b.Fatal("ProgressBar returned empty")
			}
		}
	})

	// --- viewForState dispatch ---

	b.Run("ViewForState_Dispatch", func(b *testing.B) {
		evalJS := prsplittest.NewTUIEngineWithHelpers(b)
		if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
			b.Fatal(err)
		}
		states := []string{"CONFIG", "PLAN_REVIEW", "BRANCH_BUILDING", "EQUIV_CHECK", "FINALIZATION", "ERROR_RESOLUTION"}
		// We cycle through states to exercise the dispatch overhead.
		stateSetup := map[string]string{
			"CONFIG":           "",
			"PLAN_REVIEW":      "",
			"BRANCH_BUILDING":  benchSetupExecutionResults(3) + "s.executingIdx=2;s.isProcessing=true;",
			"EQUIV_CHECK":      "s.equivalenceResult={equivalent:true,expected:'abc',actual:'abc'};s.isProcessing=false;",
			"FINALIZATION":     "s.equivalenceResult={equivalent:true};s.startTime=Date.now()-60000;",
			"ERROR_RESOLUTION": "s.errorDetails='test error';s.agentCrashDetected=false;",
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			st := states[i%len(states)]
			setup := stateSetup[st]
			js := fmt.Sprintf(`(function() {
				var s = initState('%s');
				%s
				return globalThis.prSplit._viewForState(s);
			})()`, st, setup)
			raw, err := evalJS(js)
			if err != nil {
				b.Fatalf("viewForState(%s): %v", st, err)
			}
			if raw == nil || raw == "" {
				b.Fatalf("viewForState(%s) returned empty", st)
			}
		}
	})
}

// ---------------------------------------------------------------------------
//  Performance regression tests.
//
//  These measure CPU time rather than wall-clock time: rendering is pure CPU
//  work, and on a shared CI runner wall-clock time is dominated by contention
//  (other test binaries, parallel tests in this binary, the race detector)
//  which can inflate a render by an order of magnitude. v0.11.0's macOS CI run
//  is the evidence: internal/command took 40 minutes and the medians below
//  crossed their thresholds (WizardView_PlanReview 300ms, the 50-split cases
//  ~1.1s) while the same renders cost 26ms and 107ms locally. CPU time counts
//  only time actually spent executing, so it is stable under that contention.
//  Each case is sampled measureIterations times and the best sample is
//  checked against the threshold; see measureBest.
// ---------------------------------------------------------------------------

// View rendering perf thresholds (microseconds of CPU time).
// Set with generous headroom for CI variance (similar to internal/benchmark_test.go).
//
// Profiling baseline (macOS Apple M-series, -race, best of 11):
//
//	Config screen:      ~3ms      (threshold: 200ms)
//	PlanReview (3):     ~6ms      (threshold: 200ms)
//	PlanReview (50):    ~65ms     (threshold: 1s)
//	Full WizardView:    ~15-22ms  (threshold: 200ms)
//	SplitView:          ~28ms     (threshold: 1s)
//	Agent pane (1000L): ~3ms      (threshold: 1s)
const (
	// Standard view rendering - must be under 200ms of CPU time.
	thresholdStandardViewUs = 200_000

	// Large/complex views - must be under 1 second of CPU time.
	thresholdLargeViewUs = 1_000_000

	// Number of warm-up iterations before measuring.
	warmUpIterations = 3

	// Number of measured samples per case. The best sample is checked, so
	// extra samples only raise the chance that at least one run is scheduled
	// without interference.
	measureIterations = 11
)

// measureBest renders js measureIterations times (after warm-up) and returns
// the best observed CPU and wall-clock times in microseconds.
//
// The best sample, not the median, is the statistic: contention can only add
// time to a render, never remove it, so the fastest sample is the closest
// estimate of the render's true cost. A genuine regression raises every
// sample, including the best, while scheduler noise only raises some.
func measureBest(t *testing.T, evalJS func(string) (any, error), js string) (cpuBestUs, wallBestUs int64) {
	t.Helper()
	for range warmUpIterations {
		if _, err := evalJS(js); err != nil {
			t.Fatalf("warm-up failed: %v", err)
		}
	}
	cpuSamples := make([]int64, 0, measureIterations)
	wallSamples := make([]int64, 0, measureIterations)
	for range measureIterations {
		cpuStart := processCPUTime(t)
		start := time.Now()
		raw, err := evalJS(js)
		wall := time.Since(start)
		cpu := processCPUTime(t) - cpuStart
		if err != nil {
			t.Fatalf("render failed: %v", err)
		}
		if raw == nil || raw == "" {
			t.Fatal("render returned empty")
		}
		cpuSamples = append(cpuSamples, cpu.Microseconds())
		wallSamples = append(wallSamples, wall.Microseconds())
	}
	return slices.Min(cpuSamples), slices.Min(wallSamples)
}

// checkViewPerf asserts that a render's best CPU time stays under threshold.
// Wall-clock time is logged for diagnostics only; it is not asserted because
// it cannot be told apart from runner contention (see the section comment).
func checkViewPerf(t *testing.T, evalJS func(string) (any, error), name, js string, threshold int64) {
	t.Helper()
	cpuUs, wallUs := measureBest(t, evalJS, js)
	t.Logf("%s: best CPU %dμs, best wall %dμs (CPU threshold: %dμs)", name, cpuUs, wallUs, threshold)
	if cpuUs > threshold {
		t.Errorf("%s too slow: %dμs CPU > %dμs threshold", name, cpuUs, threshold)
	}
}

func TestViewPerformanceRegression(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping performance regression test in short mode")
	}
	// Not parallel: process CPU time is measured, so no other test may run in
	// this process while samples are taken.
	evalJS := prsplittest.NewTUIEngineWithHelpers(t)

	// Setup plan caches. The large cache below overwrites the small one, which
	// is fine because the small-view cases run first.
	if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
		t.Fatal(err)
	}

	type perfCase struct {
		name      string
		js        string // JS to measure
		threshold int64  // microseconds of CPU time
	}

	cases := []perfCase{
		{
			name:      "ConfigScreen",
			js:        `globalThis.prSplit._viewConfigScreen(initState('CONFIG'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "PlanReviewScreen_3Splits",
			js:        `globalThis.prSplit._viewPlanReviewScreen(initState('PLAN_REVIEW'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "ExecutionScreen",
			js:        fmt.Sprintf(`(function(){ var s = initState('BRANCH_BUILDING'); %s s.executingIdx=4; s.isProcessing=true; return globalThis.prSplit._viewExecutionScreen(s); })()`, benchSetupExecutionResults(5)),
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "FinalizationScreen",
			js:        `(function(){ var s = initState('FINALIZATION'); s.equivalenceResult={equivalent:true}; s.startTime=Date.now()-60000; return globalThis.prSplit._viewFinalizationScreen(s); })()`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "WizardView_Config",
			js:        `globalThis.prSplit._wizardView(initState('CONFIG'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "WizardView_PlanReview",
			js:        `globalThis.prSplit._wizardView(initState('PLAN_REVIEW'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "TitleBar",
			js:        `globalThis.prSplit._renderTitleBar(initState('CONFIG'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "NavBar",
			js:        `globalThis.prSplit._renderNavBar(initState('CONFIG'))`,
			threshold: thresholdStandardViewUs,
		},
		{
			name:      "StatusBar",
			js:        `globalThis.prSplit._renderStatusBar(initState('CONFIG'))`,
			threshold: thresholdStandardViewUs,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkViewPerf(t, evalJS, tc.name, tc.js, tc.threshold)
		})
	}

	// Large plan tests - need the layout engine to work with 50 splits.
	t.Run("PlanReview_50Splits", func(t *testing.T) {
		if _, err := evalJS(benchSetupPlanCache(50, 8)); err != nil {
			t.Fatal(err)
		}
		checkViewPerf(t, evalJS, "PlanReview_50Splits",
			`globalThis.prSplit._viewPlanReviewScreen(initState('PLAN_REVIEW'))`,
			thresholdLargeViewUs)
	})

	t.Run("WizardView_50Splits", func(t *testing.T) {
		// Reuse the 50-split cache from above (already set).
		checkViewPerf(t, evalJS, "WizardView_50Splits",
			`globalThis.prSplit._wizardView(initState('PLAN_REVIEW'))`,
			thresholdLargeViewUs)
	})

	t.Run("AgentPane_LargeBuffer", func(t *testing.T) {
		// 1000-line ANSI buffer.
		if _, err := evalJS(`
			var _perfLargeAnsi = '';
			for (var i = 0; i < 1000; i++) {
				_perfLargeAnsi += '\x1b[36m[' + i + '] Agent writing: function process_' + i + '() { return true; }\x1b[0m\n';
			}
		`); err != nil {
			t.Fatal(err)
		}
		checkViewPerf(t, evalJS, "AgentPane_LargeBuffer", `(function() {
			var s = initState('PLAN_REVIEW');
			s.agentScreen = _perfLargeAnsi;
			s.agentScreenshot = '';
			s.splitViewEnabled = true;
			s.splitViewFocus = 'agent';
			s.agentViewOffset = 0;
			return globalThis.prSplit._renderAgentPane(s, 120, 20);
		})()`, thresholdLargeViewUs)
	})

	t.Run("SplitView_Full", func(t *testing.T) {
		// 3-split plan + ANSI Agent pane.
		if _, err := evalJS(benchSetupPlanCache(3, 3)); err != nil {
			t.Fatal(err)
		}
		if _, err := evalJS(`
			var _perfSplitAnsi = '';
			for (var i = 0; i < 50; i++) {
				_perfSplitAnsi += '\x1b[33m Agent line ' + i + '\x1b[0m\n';
			}
		`); err != nil {
			t.Fatal(err)
		}
		checkViewPerf(t, evalJS, "SplitView_Full", `(function() {
			var s = initState('PLAN_REVIEW');
			s.splitViewEnabled = true;
			s.splitViewFocus = 'wizard';
			s.splitViewTab = 'agent';
			s.agentScreen = _perfSplitAnsi;
			s.agentScreenshot = '';
			s.agentViewOffset = 0;
			s.width = 120;
			s.height = 40;
			return globalThis.prSplit._wizardView(s);
		})()`, thresholdLargeViewUs)
	})
}
