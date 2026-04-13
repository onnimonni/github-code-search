package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/google/go-github/v68/github"
	"golang.org/x/oauth2"
)

type result struct {
	repo    string
	path    string
	stars   int
	htmlURL string
	rawURL  string
}

func main() {
	filename := flag.String("filename", "", "Filter by filename (e.g. CLAUDE.md)")
	language := flag.String("lang", "", "Filter by language (e.g. markdown)")
	limit := flag.Int("limit", 20, "Max results to fetch (max 100)")
	showContent := flag.Bool("content", false, "Print file content instead of table")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: github-code-search [flags] <keywords...>\n\n")
		fmt.Fprintf(os.Stderr, "Searches GitHub for code files, sorted by repo star count.\n\n")
		fmt.Fprintf(os.Stderr, "Examples:\n")
		fmt.Fprintf(os.Stderr, "  github-code-search -filename CLAUDE.md elixir ecto\n")
		fmt.Fprintf(os.Stderr, "  github-code-search -filename CLAUDE.md -lang markdown wallaby\n")
		fmt.Fprintf(os.Stderr, "  github-code-search -filename CLAUDE.md -content elixir credo\n\n")
		fmt.Fprintf(os.Stderr, "Env: GITHUB_TOKEN  (required for higher rate limits)\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	keywords := flag.Args()
	if len(keywords) == 0 {
		flag.Usage()
		os.Exit(1)
	}

	ctx := context.Background()
	client := newClient(ctx)

	query := buildQuery(keywords, *filename, *language)
	results, err := search(ctx, client, query, *limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "search error: %v\n", err)
		os.Exit(1)
	}

	if *showContent {
		printContent(ctx, client, results)
	} else {
		printTable(results)
	}
}

func newClient(ctx context.Context) *github.Client {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		out, err := exec.Command("gh", "auth", "token").Output()
		if err == nil {
			token = strings.TrimSpace(string(out))
		}
	}
	if token == "" {
		fmt.Fprintln(os.Stderr, "error: no GitHub token found (tried GITHUB_TOKEN and gh auth token)")
		fmt.Fprintln(os.Stderr, "  run: gh auth login")
		os.Exit(1)
	}
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	return github.NewClient(oauth2.NewClient(ctx, ts))
}

func buildQuery(keywords []string, filename, language string) string {
	q := ""
	for i, kw := range keywords {
		if i > 0 {
			q += " "
		}
		q += kw
	}
	if filename != "" {
		q += " filename:" + filename
	}
	if language != "" {
		q += " language:" + language
	}
	return q
}

func search(ctx context.Context, client *github.Client, query string, limit int) ([]result, error) {
	perPage := limit
	if perPage > 100 {
		perPage = 100
	}

	opts := &github.SearchOptions{
		Sort:  "indexed",
		Order: "desc",
		ListOptions: github.ListOptions{
			PerPage: perPage,
		},
	}

	codeResult, _, err := client.Search.Code(ctx, query, opts)
	if err != nil {
		return nil, fmt.Errorf("GitHub code search: %w", err)
	}

	// Enrich with star counts in parallel
	results := make([]result, len(codeResult.CodeResults))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5) // 5 concurrent repo lookups

	for i, cr := range codeResult.CodeResults {
		wg.Add(1)
		go func(i int, cr *github.CodeResult) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			repoName := cr.Repository.GetFullName()
			results[i] = result{
				repo:    repoName,
				path:    cr.GetPath(),
				htmlURL: cr.GetHTMLURL(),
			}

			repo, _, err := client.Repositories.Get(ctx, cr.Repository.GetOwner().GetLogin(), cr.Repository.GetName())
			if err == nil {
				results[i].stars = repo.GetStargazersCount()
			}
		}(i, cr)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		return results[i].stars > results[j].stars
	})

	return results, nil
}

func printTable(results []result) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STARS\tREPO\tPATH")
	fmt.Fprintln(w, "-----\t----\t----")
	for _, r := range results {
		fmt.Fprintf(w, "%d\t%s\t%s\n", r.stars, r.repo, r.path)
	}
	w.Flush()
}

func printContent(ctx context.Context, client *github.Client, results []result) {
	for _, r := range results {
		owner, repo := splitRepo(r.repo)
		fc, _, _, err := client.Repositories.GetContents(ctx, owner, repo, r.path, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error fetching %s/%s: %v\n", r.repo, r.path, err)
			continue
		}
		contentStr, err := fc.GetContent()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error decoding %s: %v\n", r.repo, err)
			continue
		}
		content := []byte(contentStr)

		fmt.Printf("=== %s/%s (%d stars) ===\n", r.repo, r.path, r.stars)
		fmt.Println(string(content))
		fmt.Println()
	}
}

func splitRepo(fullName string) (string, string) {
	for i, c := range fullName {
		if c == '/' {
			return fullName[:i], fullName[i+1:]
		}
	}
	return fullName, ""
}

