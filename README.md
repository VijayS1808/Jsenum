# Jsenum

Jsenum is a lightweight Go command-line tool for discovering and extracting information from JavaScript files.

It can scan a single JavaScript file, discover JavaScript resources referenced by a page, crawl a website, or process a list of targets. Jsenum extracts in-scope links, relative paths, API-like endpoints, and JavaScript source map files.

> Use Jsenum only on systems and applications you own or are authorized to test.

## Features

- Fetch and analyze JavaScript files
- Discover `.js`, `.mjs`, `.json`, and `.map` URLs from HTML `src` and `href` attributes
- Crawl pages within a target scope
- Extract absolute URLs and protocol-relative URLs
- Extract quoted relative paths
- Identify API-like endpoints containing patterns such as `/api`, `/v1`, `/graphql`, `/rest`, `/service`, `/endpoint`, or `/webhook`
- Discover source maps through `sourceMappingURL` or the `.js.map` convention
- Inspect source map `sources` and `sourcesContent` data
- Scan targets concurrently
- Generate a timestamped text report
- Support colored or silent output

## Uses

Jsenum is useful for:

- JavaScript and frontend inventory
- Authorized application security assessments
- Finding API routes and hidden application paths
- Reviewing source maps for original source paths
- Auditing third-party links and in-scope URLs
- Automated asset discovery from a target list

## Requirements

- Go 1.20 or newer
- Network access to the target
- TLS support for HTTPS targets

No third-party Go packages are required.

## Installation

### Kali Linux

```bash
sudo apt install golang-go
git clone https://github.com/VijayS1808/Jsenum.git
cd Jsenum
go build -o jsenum jsenum.go
sudo mv jsenum /usr/local/bin/
```

### Termux

```bash
pkg install golang git
git clone https://github.com/VijayS1808/Jsenum.git
cd Jsenum
go build -o jsenum jsenum.go
```

The resulting binary is available at `./jsenum`.

### Linux, macOS, or Windows

```bash
git clone https://github.com/VijayS1808/Jsenum.git
cd Jsenum
go build -o jsenum jsenum.go
```

On Windows, build an executable with:

```powershell
go build -o jsenum.exe jsenum.go
```

## Quick Start

Scan one JavaScript file:

```bash
./jsenum -u https://example.com/assets/app.js
```

Scan a page and discover JavaScript resources it references:

```bash
./jsenum -u https://example.com/
```

Enable crawling:

```bash
./jsenum -u https://example.com/ -crawl -depth 3
```

Scan multiple targets from a file:

```bash
./jsenum -l js.txt -t 20 -o report.txt -scope example.com
```

## Usage

```text
jsenum [options]
```

```text
jsenum -u https://example.com/app.js
jsenum -u https://example.com/ -crawl -depth 3
jsenum -l js.txt -t 20 -o report.txt -scope example.com
```

## Options

| Option | Default | Description |
|---|---:|---|
| `-u <url>` | none | Single target. Accepts a JavaScript file, JSON file, source map, or site URL. |
| `-l <file>` | none | File containing one target per line. Lines beginning with `#` are ignored. |
| `-o <file>` | none | Write a text report to the specified file. |
| `-t <number>` | `10` | Number of concurrent workers for scanning and crawling. |
| `-scope <domain>` | derived from the first target | Scope domain, such as `example.com`. Subdomains are included. |
| `-color` | `true` | Enable colored terminal output. Use `-color=false` to disable colors. |
| `-insecure` | `false` | Skip TLS certificate verification. |
| `-timeout <seconds>` | `15` | HTTP request timeout. |
| `-silent` | `false` | Print only discovered endpoints and links. Also disables colored output. |
| `-crawl` | `false` | Crawl target pages and discover JavaScript resources. |
| `-depth <number>` | `2` | Maximum crawl link depth. |
| `-max-pages <number>` | `500` | Page limit option. |
| `-map` | `true` | Hunt for `.map` files through source map comments and `.js.map` URLs. |

## Scope Behavior

If `-scope` is omitted, Jsenum derives it from the first target. For example, `https://app.example.com/` becomes `example.com`.

The scope includes the exact domain and its subdomains. External links and assets are excluded.

```bash
./jsenum -u https://app.example.com/assets/app.js -scope example.com
```

Use `-insecure` only for test environments that require access despite invalid or untrusted certificates:

```bash
./jsenum -u https://localhost/app.js -scope localhost -insecure
```

## Target List Example

Create `js.txt`:

```text
https://example.com/assets/app.js
https://example.com/assets/admin.js
https://app.example.com/
# https://example.com/ignored.js
```

Run Jsenum:

```bash
./jsenum -l js.txt -t 20 -scope example.com -o report.txt
```

## Crawling Example

```bash
./jsenum -u https://example.com/ \
  -crawl \
  -depth 3 \
  -t 15 \
  -scope example.com \
  -map \
  -o example-report.txt
```

The crawler:

1. Requests the starting page.
2. Finds in-scope JavaScript, JSON, and source map URLs in `src` and `href` attributes.
3. Follows in-scope HTML links up to the configured crawl depth.
4. Fetches and analyzes the discovered JavaScript resources.

## Source Map Example

For a JavaScript file that contains:

```javascript
//# sourceMappingURL=app.js.map
```

Jsenum resolves the source map URL, fetches it, records the map file, and extracts:

- Root paths found in the source map `sources` array
- Paths found in `file`
- API-like paths found inside map JSON or embedded source content

It also checks the conventional URL formed by appending `.map` to the JavaScript URL.

## Example Output

```text
[*] scope: example.com | threads: 10 | targets: 1 | mode: direct | map:on

[js] /assets/app.js (example.com)
[fetch] https://example.com/assets/app.js -> example.com (18432 bytes)
[map] https://example.com/assets/app.js.map (42120 bytes)

===== IN-SCOPE FULL LINKS =====
https://api.example.com/v1/users
https://example.com/auth/login

===== API ENDPOINTS =====
https://example.com/api/users
https://example.com/v1/orders

===== PATHS =====
/api/users
/auth/login
/assets/vendor.js

===== MAP FILES =====
https://example.com/assets/app.js.map

[+] report written: report.txt

[✓] done: 1 files | 3 links | 2 APIs | 3 paths | 1 maps | 0 errors
```

## Report Format

The text report contains:

- The report title and scope
- RFC3339 generation timestamp
- Target URLs
- Full in-scope links
- API-like endpoints
- Extracted paths
- Discovered source map files
- Fetch and parsing errors, when present

Example:

```bash
./jsenum -u https://example.com/app.js -o report.txt
```

## Silent Mode

Silent mode removes status messages and colored output while preserving discovered result sections:

```bash
./jsenum -u https://example.com/app.js -silent -o report.txt
```

To keep output plain for scripts or logs:

```bash
./jsenum -u https://example.com/app.js -color=false
```

## Notes

- Jsenum sends a desktop Firefox-style `User-Agent` header.
- JavaScript responses are limited to 8 MB per fetch.
- Duplicate links and paths are removed before output.
- Relative paths are resolved from the target or final response URL when appropriate.
- Assets such as images, stylesheets, fonts, videos, and PDFs are filtered out.
- UTM, Facebook Click ID, and Google Click ID query parameters are removed during crawl deduplication.