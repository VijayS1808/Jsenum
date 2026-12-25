package main

// jsenum - JavaScript file enumeration tool (Golang, stdlib only)
// Fetches JS files (direct list, discovered from src/href, or via crawling),
// extracts in-scope hidden links, paths & API endpoints. Also hunts .map
// source map files (sourceMappingURL + file.js.map convention) and mines
// them for original source paths / endpoints.
// Works on Kali Linux and Termux.
//
// Build:  go build -o jsenum jsenum.go
// Kali:   sudo apt install golang-go && go build -o jsenum jsenum.go
// Termux: pkg install golang && go build -o jsenum jsenum.go

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- Colors ----------
var (
	colorOn = true
	cReset  = "\033[0m"
	cRed    = "\033[91m"
	cGreen  = "\033[92m"
	cYellow = "\033[93m"
	cCyan   = "\033[96m"
	cBlue   = "\033[94m"
	cMag    = "\033[95m"
	cBold   = "\033[1m"
)

func paint(c, s string) string {
	if !colorOn {
		return s
	}
	return c + s + cReset
}

// ---------- Regexes for extraction ----------
var (
	rxAbsURL  = regexp.MustCompile(`https?://[^\s'"<>\)\]\}]+`)                      // absolute URLs
	rxProto   = regexp.MustCompile(`(?m)(?:^|[\s"'(=])//([a-zA-Z0-9][^\s'"<>\)\]]+)`)  // protocol-relative //host/path
	rxPath    = regexp.MustCompile(`(?m)["'](/[a-zA-Z0-9_\-][a-zA-Z0-9_\-./{}$:@?=&%+,;#~]*?)["']`) // quoted relative paths
	rxSrcHref = regexp.MustCompile(`(?is)(?:src|href)\s*=\s*["']([^"']+)["']`)        // src/href from HTML
	rxHref    = regexp.MustCompile(`(?is)<a[^>]+href\s*=\s*["']([^"']+)["']`)         // <a href> links for crawler
	rxAPI     = regexp.MustCompile(`(?im)/(?:api|v[0-9]+|graphql|rest|service|endpoint|webhook)[a-zA-Z0-9_\-./{}?=&%]*`)
	rxSrcMap  = regexp.MustCompile(`(?m)sourceMappingURL=([^\s'"]+\.map)`)            // source map reference in JS
)

func isAsset(u string) bool {
	low := strings.ToLower(u)
	for _, e := range []string{".png", ".jpg", ".jpeg", ".gif", ".svg", ".css", ".ico",
		".woff", ".woff2", ".ttf", ".eot", ".mp4", ".mp3", ".webp", ".pdf", ".zip"} {
		if strings.HasSuffix(strings.Split(low, "?")[0], e) {
			return true
		}
	}
	return false
}

func isJS(u string) bool {
	low := strings.ToLower(strings.Split(u, "?")[0])
	return strings.HasSuffix(low, ".js") || strings.HasSuffix(low, ".mjs")
}

func isJSON(u string) bool {
	return strings.HasSuffix(strings.ToLower(strings.Split(u, "?")[0]), ".json")
}

func normalizeForVisit(u *url.URL) string {
	u.Fragment = ""
	q := u.Query()
	for _, k := range []string{"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content", "fbclid", "gclid"} {
		q.Del(k)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

type Result struct {
	Target   string
	FinalURL string
	Links    map[string]bool // full in-scope URLs (deduped)
	Paths    map[string]bool // in-scope relative paths
	APIs     map[string]bool // endpoint-looking full links
	Maps     map[string]bool // .map files found (URL -> true)
	Err      string
}

func inScope(host, scope string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		return true
	}
	if host == scope {
		return true
	}
	return strings.HasSuffix(host, "."+scope)
}

func extract(base *url.URL, body []byte, scope string, res *Result) {
	s := string(body)

	addLink := func(u string) {
		u = strings.TrimRight(u, ",.;)']}\"")
		if u == "" || isAsset(u) {
			return
		}
		pu, err := url.Parse(u)
		if err != nil || pu.Host == "" {
			return
		}
		if inScope(pu.Host, scope) {
			res.Links[pu.Scheme+"://"+pu.Host+pu.Path] = true
		}
	}

	// 1) absolute URLs
	for _, m := range rxAbsURL.FindAllString(s, -1) {
		addLink(m)
	}

	// 2) protocol-relative //host/path
	for _, m := range rxProto.FindAllStringSubmatch(s, -1) {
		addLink("https://" + m[1])
	}

	// 3) quoted relative paths -> resolve against base URL
	for _, m := range rxPath.FindAllStringSubmatch(s, -1) {
		p := m[1]
		if strings.Contains(p, "//") || strings.Contains(p, " ") || isAsset(p) {
			continue
		}
		if inScope(base.Host, scope) {
			res.Paths[p] = true
			if rxAPI.MatchString(p) {
				full := base.Scheme + "://" + base.Host + p
				res.APIs[full] = true
				res.Links[full] = true
			}
		}
	}

	// 4) API endpoints anywhere (even without leading quote)
	for _, m := range rxAPI.FindAllString(s, -1) {
		if inScope(base.Host, scope) {
			res.APIs[base.Scheme+"://"+base.Host+m] = true
		}
	}
}

func fetch(client *http.Client, u string) (string, []byte, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return u, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; Kali; rv:115.0) Gecko/20100101 Firefox/115.0")
	resp, err := client.Do(req)
	if err != nil {
		return u, nil, err
	}
	defer resp.Body.Close()
	lim := io.LimitReader(resp.Body, 8<<20) // 8MB cap
	b, err := io.ReadAll(lim)
	final := resp.Request.URL.String()
	return final, b, err
}

// mapJSON mirrors the parts of a source map we care about.
type mapJSON struct {
	Sources []string `json:"sources"`
	File    string   `json:"file"`
}

// huntMaps finds and parses .map files for a JS response. It tries:
//  1. //# sourceMappingURL=... reference inside the JS
//  2. the file.js.map convention (appending ".map")
// Parsed "sources" entries are added as paths/links; the raw map body (which
// often embeds full original source code in sourcesContent) is also mined
// with the standard extractor.
func huntMaps(client *http.Client, res *Result, base *url.URL, body []byte, scope string, silent bool) {
	candidates := []string{}

	// 1) sourceMappingURL comment (always near the end of the file)
	tail := body
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	for _, m := range rxSrcMap.FindAllStringSubmatch(string(tail), -1) {
		mu, err := url.Parse(m[1])
		if err != nil {
			continue
		}
		if !mu.IsAbs() {
			mu = base.ResolveReference(mu)
		}
		if inScope(mu.Host, scope) {
			candidates = append(candidates, mu.String())
		}
	}

	// 2) file.js.map convention
	candidates = append(candidates, base.Scheme+"://"+base.Host+base.Path+".map")

	for _, cu := range candidates {
		if res.Maps[cu] {
			continue
		}
		_, mb, err := fetch(client, cu)
		if err != nil || len(mb) == 0 {
			continue
		}
		// must look like a source map JSON
		if !strings.Contains(string(mb[:min(len(mb), 200)]), "sources") {
			continue
		}
		res.Maps[cu] = true
		if !silent {
			fmt.Printf("%s %s (%d bytes)\n", paint(cMag, "[map]"), cu, len(mb))
		}

		// parse "sources" array -> original file paths (often full repo paths)
		var sm mapJSON
		if json.Unmarshal(mb, &sm) == nil {
			for _, src := range sm.Sources {
				src = strings.TrimSpace(src)
				if src == "" {
					continue
				}
				if su, err := url.Parse(src); err == nil && su.Host != "" {
					// source is a full URL
					if inScope(su.Host, scope) {
						res.Links[su.Scheme+"://"+su.Host+su.Path] = true
						res.Paths[su.Path] = true
					}
				} else if strings.HasPrefix(src, "/") {
					res.Paths[src] = true
					if rxAPI.MatchString(src) {
						full := base.Scheme + "://" + base.Host + src
						res.APIs[full] = true
						res.Links[full] = true
					}
				} else if strings.Contains(src, "/") {
					// relative repo path like src/api/client.js
					res.Paths["/"+src] = true
					if rxAPI.MatchString(src) {
						full := base.Scheme + "://" + base.Host + "/" + src
						res.APIs[full] = true
						res.Links[full] = true
					}
				}
			}
			if sm.File != "" {
				res.Paths["/"+sm.File] = true
			}
		}

		// mine the whole map body: sourcesContent holds original source code
		mu, _ := url.Parse(cu)
		extract(mu, mb, scope, res)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func worker(client *http.Client, scope string, huntMap bool, silent bool, jobs <-chan string, out chan<- Result, wg *sync.WaitGroup) {
	defer wg.Done()
	for u := range jobs {
		res := Result{Target: u, Links: map[string]bool{}, Paths: map[string]bool{}, APIs: map[string]bool{}, Maps: map[string]bool{}}
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" {
			res.Err = "bad URL"
			out <- res
			continue
		}
		final, body, err := fetch(client, u)
		if err != nil {
			res.Err = err.Error()
			out <- res
			continue
		}
		fu, _ := url.Parse(final)
		fmt.Printf("%s %s %s (%d bytes)\n", paint(cBlue, "[fetch]"), u, paint(cCyan, "-> "+fu.Host), len(body))
		extract(fu, body, scope, &res)
		if huntMap && isJS(u) {
			huntMaps(client, &res, fu, body, scope, silent)
		}
		out <- res
	}
}

// ---------- Crawler ----------
type CrawlResult struct {
	JSURLs []string
	Pages  int
}

func crawl(client *http.Client, start string, scope string, depth, threads int, silent bool) CrawlResult {
	visited := map[string]bool{}
	jsSeen := map[string]bool{}
	jsURLs := []string{}
	var mu sync.Mutex
	pages := 0

	frontier := []string{start}
	visited[normalizeForVisit(mustParse(start))] = true

	for d := 0; d < depth && len(frontier) > 0; d++ {
		if !silent {
			fmt.Printf("%s depth %d | %d pages in queue\n", paint(cMag, "[crawl]"), d+1, len(frontier))
		}

		jobs := make(chan string, threads)
		type pageOut struct {
			final string
			body  []byte
			err   error
		}
		out := make(chan pageOut, threads)
		var wg sync.WaitGroup

		for i := 0; i < threads; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for u := range jobs {
					final, body, err := fetch(client, u)
					out <- pageOut{final, body, err}
				}
			}()
		}
		go func() {
			for _, u := range frontier {
				jobs <- u
			}
			close(jobs)
			wg.Wait()
			close(out)
		}()

		next := []string{}
		for r := range out {
			if r.err != nil {
				if !silent {
					fmt.Fprintf(os.Stderr, "%s %s: %v\n", paint(cRed, "[err]"), r.final, r.err)
				}
				continue
			}
			mu.Lock()
			pages++
			mu.Unlock()
			fu, err := url.Parse(r.final)
			if err != nil {
				continue
			}
			if !silent {
				fmt.Printf("%s %s (%d bytes)\n", paint(cGreen, "[page]"), r.final, len(r.body))
			}

			// collect in-scope JS + JSON + MAP from src/href of this page
			for _, m := range rxSrcHref.FindAllStringSubmatch(string(r.body), -1) {
				link := m[1]
				lu, err := url.Parse(link)
				if err != nil {
					continue
				}
				if !lu.IsAbs() {
					lu = fu.ResolveReference(lu)
				}
				low := strings.ToLower(strings.Split(lu.String(), "?")[0])
				if inScope(lu.Host, scope) && (isJS(low) || isJSON(low) || strings.HasSuffix(low, ".map")) {
					s := lu.String()
					mu.Lock()
					if !jsSeen[s] {
						jsSeen[s] = true
						jsURLs = append(jsURLs, s)
						if !silent {
							fmt.Printf("%s %s\n", paint(cYellow, "[js]"), s)
						}
					}
					mu.Unlock()
				}
			}

			// collect in-scope <a href> links for next depth level
			for _, m := range rxHref.FindAllStringSubmatch(string(r.body), -1) {
				link := m[1]
				if strings.HasPrefix(link, "javascript:") || strings.HasPrefix(link, "mailto:") ||
					strings.HasPrefix(link, "tel:") || link == "#" {
					continue
				}
				lu, err := url.Parse(link)
				if err != nil {
					continue
				}
				if !lu.IsAbs() {
					lu = fu.ResolveReference(lu)
				}
				if !inScope(lu.Host, scope) || isAsset(lu.String()) || isJS(lu.String()) || isJSON(lu.String()) {
					continue
				}
				key := normalizeForVisit(lu)
				mu.Lock()
				if !visited[key] {
					visited[key] = true
					next = append(next, key)
				}
				mu.Unlock()
			}
		}
		frontier = next
	}
	return CrawlResult{JSURLs: jsURLs, Pages: pages}
}

func mustParse(u string) *url.URL {
	p, _ := url.Parse(u)
	return p
}

func main() {
	var (
		fu       = flag.String("u", "", "single target: JS file URL, or site URL to discover in-scope JS files / crawl")
		fl       = flag.String("l", "", "file with target list (js.txt) - one JS URL or site URL per line")
		fo       = flag.String("o", "", "write report to file (txt)")
		ft       = flag.Int("t", 10, "number of threads (JS scanning and crawling)")
		fscope   = flag.String("scope", "", "scope domain, e.g. example.com (default: derived from each target host)")
		fcolor   = flag.Bool("color", true, "colored output (use -color=false to disable)")
		finsec   = flag.Bool("insecure", false, "skip TLS certificate verification")
		ftimeout = flag.Int("timeout", 15, "HTTP timeout in seconds")
		fsilent  = flag.Bool("silent", false, "only print found endpoints/links")
		fcrawl   = flag.Bool("crawl", false, "crawl target pages within scope to discover JS files")
		fdepth   = flag.Int("depth", 2, "crawl depth (max link hops, default 2)")
		fmaxp    = flag.Int("max-pages", 500, "maximum pages to crawl")
		fmap     = flag.Bool("map", true, "hunt .map source map files (sourceMappingURL + file.js.map)")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "jsenum v1.2 - JS file enumerator (crawler + source map hunter)\n\nUsage:\n"+
			"  jsenum -u https://target.com/app.js\n"+
			"  jsenum -u https://target.com/ -crawl -depth 3\n"+
			"  jsenum -l js.txt -t 20 -o report.txt -scope example.com\n\nOptions:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	colorOn = *fcolor && !*fsilent
	if !*fcolor {
		colorOn = false
	}

	targets := []string{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !strings.HasPrefix(s, "#") {
			targets = append(targets, s)
		}
	}
	if *fu != "" {
		add(*fu)
	}
	if *fl != "" {
		f, err := os.Open(*fl)
		if err != nil {
			fmt.Fprintln(os.Stderr, "list error:", err)
			os.Exit(1)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			add(sc.Text())
		}
		f.Close()
	}
	if len(targets) == 0 {
		flag.Usage()
		os.Exit(1)
	}

	for i, t := range targets {
		if !strings.HasPrefix(t, "http://") && !strings.HasPrefix(t, "https://") {
			targets[i] = "https://" + t
		}
	}

	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: *finsec}}
	client := &http.Client{Transport: tr, Timeout: time.Duration(*ftimeout) * time.Second}

	scope := strings.ToLower(*fscope)
	if scope == "" {
		if u, err := url.Parse(targets[0]); err == nil {
			h := u.Hostname()
			parts := strings.Split(h, ".")
			if len(parts) >= 2 {
				scope = strings.Join(parts[len(parts)-2:], ".")
			} else {
				scope = h
			}
		}
	}
	if !*fsilent {
		mode := "direct"
		if *fcrawl {
			mode = fmt.Sprintf("crawl (depth %d, max %d pages)", *fdepth, *fmaxp)
		}
		mapNote := "map:off"
		if *fmap {
			mapNote = "map:on"
		}
		fmt.Printf("%s scope: %s | threads: %d | targets: %d | mode: %s | %s\n\n",
			paint(cBold+cYellow, "[*]"), paint(cCyan, scope), *ft, len(targets), mode, mapNote)
	}

	jsURLs := []string{}

	// Phase A: gather JS files
	for _, t := range targets {
		if (isJS(t) || isJSON(t) || strings.HasSuffix(t, ".map")) && !*fcrawl {
			jsURLs = append(jsURLs, t)
			continue
		}
		if *fcrawl {
			start := t
			if isJS(t) || isJSON(t) || strings.HasSuffix(t, ".map") {
				if u, err := url.Parse(t); err == nil {
					start = u.Scheme + "://" + u.Host + "/"
				}
			}
			cr := crawl(client, start, scope, *fdepth, *ft, *fsilent)
			if len(cr.JSURLs) == 0 && !*fsilent {
				fmt.Printf("%s no in-scope JS discovered crawling %s\n", paint(cYellow, "[js]"), start)
			}
			jsURLs = append(jsURLs, cr.JSURLs...)
			continue
		}
		// no crawl: single-page src/href discovery
		final, body, err := fetch(client, t)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s %s: %v\n", paint(cRed, "[err]"), t, err)
			continue
		}
		bu, _ := url.Parse(final)
		for _, m := range rxSrcHref.FindAllStringSubmatch(string(body), -1) {
			link := m[1]
			lu, err := url.Parse(link)
			if err != nil {
				continue
			}
			if !lu.IsAbs() {
				lu = bu.ResolveReference(lu)
			}
			low := strings.ToLower(strings.Split(lu.String(), "?")[0])
			if inScope(lu.Host, scope) && (isJS(low) || isJSON(low) || strings.HasSuffix(low, ".map")) {
				jsURLs = append(jsURLs, lu.String())
				if !*fsilent {
					fmt.Printf("%s %s %s\n", paint(cYellow, "[js]"), link, paint(cCyan, "("+lu.Host+")"))
				}
			}
		}
	}

	// dedup
	seen := map[string]bool{}
	tmp := jsURLs
	jsURLs = nil
	for _, j := range tmp {
		if !seen[j] {
			seen[j] = true
			jsURLs = append(jsURLs, j)
		}
	}
	if len(jsURLs) == 0 {
		if !*fsilent {
			fmt.Println(paint(cRed, "[!] nothing to scan"))
		}
		os.Exit(0)
	}

	// Phase B: fetch JS files concurrently & extract (+ maps)
	jobs := make(chan string, *ft)
	out := make(chan Result, *ft)
	var wg sync.WaitGroup
	for i := 0; i < *ft; i++ {
		wg.Add(1)
		go worker(client, scope, *fmap, *fsilent, jobs, out, &wg)
	}
	go func() {
		for _, j := range jsURLs {
			jobs <- j
		}
		close(jobs)
		wg.Wait()
		close(out)
	}()

	A := struct {
		links, paths, apis, maps map[string]bool
		errs                     []string
	}{links: map[string]bool{}, paths: map[string]bool{}, apis: map[string]bool{}, maps: map[string]bool{}}
	for r := range out {
		if r.Err != "" {
			A.errs = append(A.errs, fmt.Sprintf("%s : %s", r.Target, r.Err))
			continue
		}
		for k := range r.Links {
			A.links[k] = true
		}
		for k := range r.Paths {
			A.paths[k] = true
		}
		for k := range r.APIs {
			A.apis[k] = true
		}
		for k := range r.Maps {
			A.maps[k] = true
		}
	}

	if !*fsilent {
		fmt.Println()
	}
	fmt.Printf("%s\n", paint(cBold+cGreen, "===== IN-SCOPE FULL LINKS ====="))
	for _, l := range sortedKeys(A.links) {
		fmt.Println(paint(cGreen, l))
	}
	fmt.Printf("%s\n", paint(cBold+cYellow, "===== API ENDPOINTS ====="))
	for _, a := range sortedKeys(A.apis) {
		fmt.Println(paint(cYellow, a))
	}
	fmt.Printf("%s\n", paint(cBold+cBlue, "===== PATHS ====="))
	for _, p := range sortedKeys(A.paths) {
		fmt.Println(paint(cBlue, p))
	}
	fmt.Printf("%s\n", paint(cBold+cMag, "===== MAP FILES ====="))
	for _, m := range sortedKeys(A.maps) {
		fmt.Println(paint(cMag, m))
	}

	if *fo != "" {
		var b strings.Builder
		b.WriteString("jsenum report\nscope: " + scope + "\ngenerated: " + time.Now().Format(time.RFC3339) + "\n\n")
		b.WriteString("[TARGETS]\n")
		for _, j := range jsURLs {
			b.WriteString(j + "\n")
		}
		b.WriteString("\n[FULL LINKS]\n")
		for _, l := range sortedKeys(A.links) {
			b.WriteString(l + "\n")
		}
		b.WriteString("\n[API ENDPOINTS]\n")
		for _, a := range sortedKeys(A.apis) {
			b.WriteString(a + "\n")
		}
		b.WriteString("\n[PATHS]\n")
		for _, p := range sortedKeys(A.paths) {
			b.WriteString(p + "\n")
		}
		b.WriteString("\n[MAP FILES]\n")
		for _, m := range sortedKeys(A.maps) {
			b.WriteString(m + "\n")
		}
		if len(A.errs) > 0 {
			b.WriteString("\n[ERRORS]\n")
			for _, e := range A.errs {
				b.WriteString(e + "\n")
			}
		}
		if err := os.WriteFile(*fo, []byte(b.String()), 0644); err != nil {
			fmt.Fprintln(os.Stderr, "report write error:", err)
		} else if !*fsilent {
			fmt.Printf("\n%s report written: %s\n", paint(cBold+cCyan, "[+]"), *fo)
		}
	}

	if !*fsilent {
		fmt.Printf("\n%s done: %d files | %d links | %d APIs | %d paths | %d maps | %d errors\n",
			paint(cBold+cGreen, "[✓]"), len(jsURLs), len(A.links), len(A.apis), len(A.paths), len(A.maps), len(A.errs))
	}
}

func sortedKeys(m map[string]bool) []string {
	s := make([]string, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}
