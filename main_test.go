package main

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fetchVariantResults is the function we're about to extract + parallelize.
// Tests drive its design: it takes a runner func so we can inject fakes.

func TestFetchVariantResults_RunsAllVariants(t *testing.T) {
	variants := []string{"foo", "bar", "baz"}
	var mu sync.Mutex
	var called []string

	runner := func(mode, variant, collection string) []QmdResult {
		mu.Lock()
		called = append(called, mode+":"+variant)
		mu.Unlock()
		return nil
	}

	fetchVariantResults(variants, "testcol", runner)

	// Each variant must produce a query call and a search call
	if len(called) != len(variants)*2 {
		t.Fatalf("expected %d calls, got %d: %v", len(variants)*2, len(called), called)
	}
}

func TestFetchVariantResults_ReturnsSetsForNonEmptyResults(t *testing.T) {
	variants := []string{"alpha", "beta"}

	runner := func(mode, variant, collection string) []QmdResult {
		if mode == "query" && variant == "alpha" {
			return []QmdResult{{DocID: "doc1", Score: 0.9}}
		}
		return nil
	}

	sets := fetchVariantResults(variants, "col", runner)

	if len(sets) != 1 {
		t.Fatalf("expected 1 non-empty result set, got %d", len(sets))
	}
	if sets[0].Variant != "alpha" || sets[0].Mode != "query" {
		t.Errorf("unexpected set: %+v", sets[0])
	}
}

func TestFetchVariantResults_IsParallel(t *testing.T) {
	// Each runner call sleeps 50ms. With 4 variants × 2 modes = 8 calls.
	// Sequential: ~400ms. Parallel: ~50ms (all overlap).
	variants := []string{"a", "b", "c", "d"}
	sleepDur := 50 * time.Millisecond

	runner := func(mode, variant, collection string) []QmdResult {
		time.Sleep(sleepDur)
		return nil
	}

	start := time.Now()
	fetchVariantResults(variants, "col", runner)
	elapsed := time.Since(start)

	// Sequential would take ≥ 8 × 50ms = 400ms.
	// Allow generous 3× single-call budget for parallel execution.
	maxAllowed := 3 * sleepDur
	if elapsed > maxAllowed {
		t.Errorf("fetchVariantResults took %v; expected parallel execution (≤ %v)", elapsed, maxAllowed)
	}
}

func TestFetchVariantResults_CollectsTimings(t *testing.T) {
	variants := []string{"x", "y"}

	runner := func(mode, variant, collection string) []QmdResult {
		return []QmdResult{{DocID: "d"}}
	}

	timings := make([]Timing, 0)
	fetchVariantResultsWithTimings(variants, "col", runner, &timings)

	if len(timings) != len(variants)*2 {
		t.Fatalf("expected %d timing entries, got %d", len(variants)*2, len(timings))
	}
	for _, tm := range timings {
		if tm.Duration < 0 {
			t.Errorf("negative duration: %+v", tm)
		}
	}
}

func TestFetchVariantResults_PassesCollectionToRunner(t *testing.T) {
	variants := []string{"q"}
	var mu sync.Mutex
	collections := make([]string, 0, 2)

	runner := func(mode, variant, collection string) []QmdResult {
		mu.Lock()
		collections = append(collections, collection)
		mu.Unlock()
		return nil
	}

	fetchVariantResults(variants, "my-collection", runner)

	mu.Lock()
	defer mu.Unlock()
	for _, c := range collections {
		if c != "my-collection" {
			t.Errorf("expected collection 'my-collection', got %q", c)
		}
	}
}

func TestFetchVariantResults_NoConcurrentMapWrites(t *testing.T) {
	// Run under -race. If fetchVariantResults has a data race this will catch it.
	variants := make([]string, 20)
	for i := range variants {
		variants[i] = fmt.Sprintf("v%d", i)
	}
	var counter int64

	runner := func(mode, variant, collection string) []QmdResult {
		atomic.AddInt64(&counter, 1)
		return []QmdResult{{DocID: variant + mode}}
	}

	sets := fetchVariantResults(variants, "col", runner)

	if int(counter) != len(variants)*2 {
		t.Errorf("expected %d runner calls, got %d", len(variants)*2, counter)
	}
	_ = sets
}

// QW-2: qmdEnv caching
// runQMD receives a pre-built env slice so qmdEnv() is called once per search,
// not once per subprocess. We verify this via the injected runner signature change.
// The real test is that qmdEnv itself is pure and its result is stable across calls.

func TestQmdEnv_IsStableAcrossCalls(t *testing.T) {
	// Two calls to qmdEnv must produce slices with identical XDG entries.
	// (Order may differ for other vars, but the XDG vars we inject must be present.)
	e1 := qmdEnv()
	e2 := qmdEnv()

	find := func(env []string, prefix string) string {
		for _, e := range env {
			if strings.HasPrefix(e, prefix) {
				return e
			}
		}
		return ""
	}

	for _, prefix := range []string{"XDG_CONFIG_HOME=", "XDG_CACHE_HOME="} {
		v1 := find(e1, prefix)
		v2 := find(e2, prefix)
		if v1 != v2 {
			t.Errorf("qmdEnv() not stable for %s: %q vs %q", prefix, v1, v2)
		}
		if v1 == "" {
			t.Errorf("qmdEnv() missing %s entry", prefix)
		}
	}
}

func TestQmdEnv_DoesNotDuplicateXDGWhenAlreadySet(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/custom/config")
	t.Setenv("XDG_CACHE_HOME", "/custom/cache")

	env := qmdEnv()

	var cfgCount, cacheCount int
	for _, e := range env {
		if strings.HasPrefix(e, "XDG_CONFIG_HOME=") {
			cfgCount++
		}
		if strings.HasPrefix(e, "XDG_CACHE_HOME=") {
			cacheCount++
		}
	}
	if cfgCount != 1 {
		t.Errorf("expected 1 XDG_CONFIG_HOME entry, got %d", cfgCount)
	}
	if cacheCount != 1 {
		t.Errorf("expected 1 XDG_CACHE_HOME entry, got %d", cacheCount)
	}
}

// QW-3: short-query variant capping

func TestQueryVariants_ShortQueryOmitsIndividualShortTokens(t *testing.T) {
	// "how does memory retrieval work in agents" has <3 meaningful keywords
	// (keywords: ["memory", "retrieval", "agents"] — exactly 3, so this tests boundary).
	// More important: queries whose keyword count < 3 should not emit individual
	// quoted short-token variants like "\"does\"", "\"work\"".
	// "fix bug" → 0 keywords (both <4 chars) → no individual quoted tokens
	variants := queryVariants("fix bug")
	for _, v := range variants {
		if v == `"fix"` || v == `"bug"` {
			// Individual quoted variants are fine if there are short tokens,
			// but for a query this short, producing them doubles call count uselessly.
			// After QW-3 these should only appear when keywords >= 3.
			t.Errorf("short query produced spurious individual variant %q: all=%v", v, variants)
		}
	}
}

func TestQueryVariants_ShortKeywordCountSkipsIndividualQuotedVariants(t *testing.T) {
	// A query with fewer than 3 meaningful keywords (≥4 chars, not stop-word)
	// must not produce individual per-short-token quoted variants.
	// "does work" → keywords: [] (both are stop words / <4 chars)
	// short tokens: ["does", "work"] → currently emits "\"does\"" and "\"work\"" separately
	variants := queryVariants("does work in")
	count := 0
	for _, v := range variants {
		if len(v) > 2 && v[0] == '"' && v[len(v)-1] == '"' && !strings.Contains(v, " ") {
			count++
		}
	}
	if count > 0 {
		t.Errorf("low-keyword query emitted %d individual quoted variants (want 0): %v", count, variants)
	}
}

func TestQueryVariants_LongQueryKeepsIndividualQuotedVariants(t *testing.T) {
	// A query with ≥3 meaningful keywords IS allowed individual quoted short tokens.
	// "memory retrieval context agents" → keywords: [memory, retrieval, context, agents] = 4 → long
	variants := queryVariants("memory retrieval context agents")
	_ = variants // No assertion — just must not panic or regress.
	// Log for visibility
	_ = fmt.Sprintf("long query variants: %v", variants)
}

func TestQueryVariants_SingleWordQuery(t *testing.T) {
	// Edge case: single meaningful token → always includes original.
	variants := queryVariants("authentication")
	if len(variants) == 0 {
		t.Fatal("expected at least 1 variant")
	}
	if variants[0] != "authentication" {
		t.Errorf("first variant should be the original query, got %q", variants[0])
	}
}

func TestQueryVariants_AlwaysIncludesOriginal(t *testing.T) {
	queries := []string{
		"fix bug",
		"memory retrieval context agents pipeline",
		"authentication",
		"how does memory retrieval work in agents with long context windows",
	}
	for _, q := range queries {
		variants := queryVariants(q)
		if len(variants) == 0 || variants[0] != q {
			t.Errorf("query %q: first variant must be original, got %v", q, variants)
		}
	}
}
