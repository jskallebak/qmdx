package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
)

type QmdResult struct {
	DocID   string  `json:"docid,omitempty"`
	Score   float64 `json:"score,omitempty"`
	File    string  `json:"file,omitempty"`
	Title   string  `json:"title,omitempty"`
	Snippet string  `json:"snippet,omitempty"`
}

type ResultSet struct {
	Variant string
	Mode    string
	Results []QmdResult
}

type Timing struct {
	Variant  string `json:"variant"`
	Mode     string `json:"mode"`
	Duration int64  `json:"durationMs"`
}

type Output struct {
	Query          string      `json:"query"`
	Collection     string      `json:"collection"`
	Variants       []string    `json:"variants"`
	ResultSetCount int         `json:"resultSetCount"`
	Results        []QmdResult `json:"results"`
	Timings        []Timing    `json:"timings,omitempty"`
	TotalDuration  int64       `json:"totalDurationMs,omitempty"`
}

var stopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "this": {}, "that": {}, "what": {}, "when": {}, "where": {}, "how": {}, "why": {},
	"can": {}, "could": {}, "would": {}, "should": {}, "you": {}, "your": {}, "have": {}, "has": {}, "not": {}, "about": {}, "from": {},
	"was": {}, "were": {}, "are": {}, "is": {}, "its": {}, "it": {}, "let": {}, "lets": {}, "try": {}, "query": {}, "string": {},
	"long": {}, "hard": {}, "because": {}, "want": {}, "search": {}, "entire": {}, "well": {},
}

var shortStopWords = map[string]struct{}{
	"i": {}, "a": {}, "an": {}, "to": {}, "in": {}, "on": {}, "at": {}, "of": {}, "or": {}, "if": {}, "is": {}, "it": {}, "my": {}, "we": {}, "us": {}, "do": {}, "go": {},
	"let": {}, "lets": {}, "try": {}, "what": {}, "when": {}, "where": {}, "how": {}, "why": {}, "can": {}, "you": {}, "your": {}, "this": {}, "that": {}, "with": {},
	"well": {}, "was": {}, "were": {}, "are": {}, "for": {}, "from": {}, "want": {}, "long": {}, "hard": {}, "the": {}, "be": {},
}

var tokenRe = regexp.MustCompile(`[A-Za-z0-9_\-]{2,32}`)

func main() {
	var collection string
	var qmdBin string
	var withTimings bool

	root := &cobra.Command{
		Use:     "qmdx",
		Short:   "Robust QMD query wrapper",
		Version: "0.1.0",
	}

	searchCmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Run multi-variant QMD retrieval with RRF merge",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			query := strings.TrimSpace(args[0])
			if query == "" {
				return writeErr("empty query")
			}

			startAll := time.Now()
			variants := queryVariants(query)
			env := qmdEnv() // QW-2: compute once, reuse across all parallel calls
			runner := func(mode, variant, col string) []QmdResult {
				return runQMD(qmdBin, mode, variant, col, env)
			}
			var sets []ResultSet
			var timings []Timing
			if withTimings {
				timings = make([]Timing, 0)
				sets = fetchVariantResultsWithTimings(variants, collection, runner, &timings)
			} else {
				sets = fetchVariantResults(variants, collection, runner)
			}

			out := Output{
				Query:          query,
				Collection:     collection,
				Variants:       variants,
				ResultSetCount: len(sets),
				Results:        rrfMerge(sets, 60),
			}
			if withTimings {
				out.Timings = timings
				out.TotalDuration = time.Since(startAll).Milliseconds()
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(out)
		},
	}

	defaultCollection := getenv("QMD_COLLECTION", "memory-root-main")
	defaultQmd := getenv("QMD_BIN", preferredQmdBin())
	searchCmd.Flags().StringVar(&collection, "collection", defaultCollection, "QMD collection")
	searchCmd.Flags().StringVar(&qmdBin, "qmd-bin", defaultQmd, "qmd binary path")
	searchCmd.Flags().BoolVar(&withTimings, "timings", false, "include per-call timing breakdown")

	root.AddCommand(searchCmd)
	if err := root.Execute(); err != nil {
		_ = writeErr(err.Error())
		os.Exit(1)
	}
}

func tokenize(s string) []string {
	return tokenRe.FindAllString(s, -1)
}

func extractKeywords(text string, limit int) []string {
	toks := tokenize(strings.ToLower(text))
	out := make([]string, 0, limit)
	seen := map[string]struct{}{}
	for _, t := range toks {
		if _, ok := stopWords[t]; ok {
			continue
		}
		if len(t) >= 4 {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
				if len(out) == limit {
					break
				}
			}
		}
	}
	return out
}

func extractShortTokens(text string, limit int) []string {
	toks := tokenize(strings.ToLower(text))
	out := make([]string, 0, limit)
	seen := map[string]struct{}{}
	for _, t := range toks {
		if len(t) < 2 || len(t) > 4 {
			continue
		}
		if _, ok := shortStopWords[t]; ok {
			continue
		}
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			out = append(out, t)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

func queryVariants(query string) []string {
	variants := []string{query}

	kws := extractKeywords(query, 8)
	if len(kws) > 0 {
		variants = append(variants, strings.Join(kws, " "))
	}

	// QW-3: only emit short-token variants for queries rich enough to benefit.
	// Queries with <3 meaningful keywords get the quoted-all variant but not
	// individual per-token variants, halving subprocess calls for short inputs.
	shorts := extractShortTokens(query, 12)
	if len(shorts) > 0 {
		quoted := make([]string, 0, len(shorts))
		for _, s := range shorts {
			quoted = append(quoted, fmt.Sprintf("\"%s\"", s))
		}
		variants = append(variants, strings.Join(quoted, " "))
		if len(kws) >= 3 {
			for i, s := range shorts {
				if i >= 6 {
					break
				}
				variants = append(variants, fmt.Sprintf("\"%s\"", s))
			}
		}
	}

	return dedupe(variants)
}

func runQMD(qmdBin, mode, query, collection string, env []string) []QmdResult {
	cmd := exec.Command(qmdBin, mode, query, "-c", collection, "--json")
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = new(bytes.Buffer)
	if err := cmd.Run(); err != nil {
		return nil
	}
	var rows []QmdResult
	if err := json.Unmarshal(stdout.Bytes(), &rows); err != nil {
		return nil
	}
	return rows
}

// fetchVariantResults runs all variant×mode qmd calls in parallel and returns
// the non-empty ResultSets. runner(mode, variant, collection) is injectable for tests.
func fetchVariantResults(variants []string, collection string, runner func(string, string, string) []QmdResult) []ResultSet {
	type job struct {
		mode    string
		variant string
	}
	jobs := make([]job, 0, len(variants)*2)
	for _, v := range variants {
		jobs = append(jobs, job{"query", v}, job{"search", v})
	}

	results := make([][]QmdResult, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(idx int, jb job) {
			defer wg.Done()
			results[idx] = runner(jb.mode, jb.variant, collection)
		}(i, j)
	}
	wg.Wait()

	sets := make([]ResultSet, 0, len(jobs))
	for i, res := range results {
		if len(res) > 0 {
			sets = append(sets, ResultSet{Variant: jobs[i].variant, Mode: jobs[i].mode, Results: res})
		}
	}
	return sets
}

// fetchVariantResultsWithTimings is like fetchVariantResults but appends a Timing
// entry for every call into *timings (safe: appended under a mutex).
func fetchVariantResultsWithTimings(variants []string, collection string, runner func(string, string, string) []QmdResult, timings *[]Timing) []ResultSet {
	type job struct {
		mode    string
		variant string
	}
	jobs := make([]job, 0, len(variants)*2)
	for _, v := range variants {
		jobs = append(jobs, job{"query", v}, job{"search", v})
	}

	type result struct {
		rows   []QmdResult
		timing Timing
	}
	results := make([]result, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(idx int, jb job) {
			defer wg.Done()
			t0 := time.Now()
			rows := runner(jb.mode, jb.variant, collection)
			results[idx] = result{
				rows:   rows,
				timing: Timing{Variant: jb.variant, Mode: jb.mode, Duration: time.Since(t0).Milliseconds()},
			}
		}(i, j)
	}
	wg.Wait()

	sets := make([]ResultSet, 0, len(jobs))
	for i, res := range results {
		*timings = append(*timings, res.timing)
		if len(res.rows) > 0 {
			sets = append(sets, ResultSet{Variant: jobs[i].variant, Mode: jobs[i].mode, Results: res.rows})
		}
	}
	return sets
}

func rrfMerge(sets []ResultSet, k float64) []QmdResult {
	type scored struct {
		res   QmdResult
		score float64
	}
	scores := map[string]float64{}
	payload := map[string]QmdResult{}

	key := func(r QmdResult) string {
		return r.DocID + "|" + r.File + "|" + r.Snippet
	}

	for _, set := range sets {
		for i, r := range set.Results {
			rank := float64(i + 1)
			kk := key(r)
			scores[kk] += 1.0 / (k + rank)
			payload[kk] = r
		}
	}

	arr := make([]scored, 0, len(payload))
	for k, r := range payload {
		arr = append(arr, scored{res: r, score: scores[k]})
	}
	sort.SliceStable(arr, func(i, j int) bool { return arr[i].score > arr[j].score })

	out := make([]QmdResult, 0, len(arr))
	for _, s := range arr {
		out = append(out, s.res)
	}
	return out
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func getenv(k, fallback string) string {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return fallback
	}
	return v
}

func qmdEnv() []string {
	env := os.Environ()
	hasCfg := false
	hasCache := false
	for _, e := range env {
		if strings.HasPrefix(e, "XDG_CONFIG_HOME=") {
			hasCfg = true
		}
		if strings.HasPrefix(e, "XDG_CACHE_HOME=") {
			hasCache = true
		}
	}
	stateDir := getenv("OPENCLAW_STATE_DIR", filepathJoin(os.Getenv("HOME"), ".openclaw"))
	if !hasCfg {
		env = append(env, "XDG_CONFIG_HOME="+filepathJoin(stateDir, "agents/main/qmd/xdg-config"))
	}
	if !hasCache {
		env = append(env, "XDG_CACHE_HOME="+filepathJoin(stateDir, "agents/main/qmd/xdg-cache"))
	}
	return env
}

func filepathJoin(parts ...string) string {
	return strings.ReplaceAll(strings.Join(parts, "/"), "//", "/")
}

func preferredQmdBin() string {
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home != "" {
		nvm := filepathJoin(home, ".nvm/versions/node/v22.22.0/bin/qmd")
		if _, err := os.Stat(nvm); err == nil {
			return nvm
		}
	}
	return "qmd"
}

func writeErr(msg string) error {
	e := map[string]string{"error": msg}
	b, _ := json.Marshal(e)
	_, _ = os.Stderr.Write(append(b, '\n'))
	return fmt.Errorf(msg)
}
