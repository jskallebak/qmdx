package main

import (
	"fmt"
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
