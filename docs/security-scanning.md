# Security scanning

This guide shows how to check rueidis for security problems: what each tool looks for, how to install and run it on all 16 Go modules, and how to read the results. It also covers fuzzing and end-to-end checks against a fake server.

If you find a vulnerability, don't open a public issue or pull request. Report it privately through [GitHub's private vulnerability reporting](https://github.com/redis/rueidis/security/advisories/new).

## What each tool checks

| Tool | What it looks for | Needs internet? |
|---|---|---|
| `go vet` | Common coding mistakes. Comes with Go. | No |
| staticcheck | Bugs and style problems that `go vet` misses. | No |
| gosec | Risky code patterns, such as weak crypto or unchecked errors. | No |
| govulncheck | Whether the code calls a function with a published Go vulnerability, in a dependency or in the Go standard library. | Yes |
| OSV-Scanner | The versions in each `go.mod` against the [OSV.dev](https://osv.dev) vulnerability database. | Yes |
| CodeQL | Security queries that follow how data moves through the code. GitHub also runs it on rueidis's `main` branch, but not on pull requests from forks. | Only to download it |
| Go fuzzing | Crashes, found by feeding random input to a function. Comes with Go. | No |

## Install the tools

```sh
go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
go install github.com/securego/gosec/v2/cmd/gosec@v2.30.0
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install github.com/google/osv-scanner/v2/cmd/osv-scanner@v2.7.1
export PATH="$(go env GOPATH)/bin:$PATH"
```

These are the versions this guide was tested with; `@latest` installs the newest ones. staticcheck v0.8.2 is also the version rueidis's CI uses (`dockertest.sh`). `gosec -version` prints `Version: dev` when installed this way, which is normal.

### RDMA headers (only for rueidisrdma)

rueidisrdma contains C code, so on Linux the tools that compile it (`go vet`, staticcheck, gosec, govulncheck, and CodeQL for C/C++) need the RDMA development headers. Without them, the Go tools print `fatal error: rdma/rdma_cma.h: No such file or directory` for rueidisrdma and can't fully check it; the other 15 modules are checked normally.

```sh
sudo apt-get install -y libibverbs-dev librdmacm-dev
```

Without root access, unpack the packages into your home folder instead and point cgo at them:

```sh
mkdir -p ~/tools/rdma && cd ~/tools/rdma
apt-get download libibverbs-dev librdmacm-dev libibverbs1 librdmacm1t64   # librdmacm1 on older distributions
for f in *.deb; do dpkg -x "$f" root; done
export CGO_CFLAGS="-I$HOME/tools/rdma/root/usr/include"
export CGO_LDFLAGS="-L$HOME/tools/rdma/root/usr/lib/x86_64-linux-gnu"
```

The two `export` lines only last for the current terminal, so run them again in a new one.

### CodeQL

```sh
mkdir -p ~/tools && cd ~/tools
curl -LO https://github.com/github/codeql-action/releases/download/codeql-bundle-v2.27.6/codeql-bundle-linux64.tar.zst
curl -LO https://github.com/github/codeql-action/releases/download/codeql-bundle-v2.27.6/codeql-bundle-linux64.tar.zst.checksum.txt
sha256sum -c codeql-bundle-linux64.tar.zst.checksum.txt   # must print "OK"
tar --zstd -xf codeql-bundle-linux64.tar.zst              # creates ~/tools/codeql
export PATH="$HOME/tools/codeql:$PATH"
codeql version
```

The bundle contains the CodeQL program and the standard queries; it takes about 1.4 GB once unpacked. Newer bundles are on the [releases page](https://github.com/github/codeql-action/releases).

## Run the scanners

From the root of a rueidis checkout:

```sh
# go vet and staticcheck run in every module, as in rueidis's CI (dockertest.sh);
# CI ignores staticcheck lines from _test.go files
for d in $(find . -name go.mod -exec dirname {} \; | sort); do
  echo "== $d"
  (cd "$d" && { go vet ./...; staticcheck -checks "all,-ST1000,-ST1003,-ST1012,-ST1016,-ST1020,-ST1021,-U1000" ./...; })
done

# gosec, from the root, covers every folder; test files are skipped
gosec -fmt=text -color=false ./...

# govulncheck checks one module at a time
for d in $(find . -name go.mod -exec dirname {} \; | sort); do
  echo "== $d"; (cd "$d" && govulncheck -show verbose ./...)
done

# OSV-Scanner reads every go.mod at once
osv-scanner scan source -r .
osv-scanner scan source -r --all-vulns .   # also lists advisories for code that isn't called
```

Exit codes: gosec, staticcheck and OSV-Scanner exit with 1 when they report something. govulncheck fails only when the code calls a vulnerable function; an advisory for a dependency whose vulnerable code isn't called is shown, but it still exits with 0. The two loops only return the exit code of their last command, so read their output for every module.

### CodeQL

GitHub already runs CodeQL on rueidis through code scanning's default setup (`.github/workflows/codeql.yml` is disabled): it checks the Go code and the GitHub Actions workflows with the `security-extended` queries, on every push to `main` and once a week. It doesn't scan pull requests from forks, or rueidisrdma's C code, so run it locally to check a change before it's merged.

Go, for all 16 modules:

```sh
codeql database create /tmp/codeql_db_go --language=go --source-root=. --overwrite
codeql database analyze /tmp/codeql_db_go codeql/go-queries:codeql-suites/go-security-and-quality.qls \
  --format=sarif-latest --output=/tmp/codeql_go.sarif
codeql database interpret-results /tmp/codeql_db_go --format=csv \
  --output=/tmp/codeql_go.csv codeql/go-queries:codeql-suites/go-security-and-quality.qls
```

C/C++, for rueidisrdma (needs the RDMA headers):

```sh
cd rueidisrdma
codeql database create /tmp/codeql_db_cpp --language=cpp --source-root=. --overwrite --command="go build -a ./..."
codeql database analyze /tmp/codeql_db_cpp codeql/cpp-queries:codeql-suites/cpp-security-and-quality.qls \
  --format=sarif-latest --output=/tmp/codeql_cpp_rueidisrdma.sarif
```

- `database create` reads the code (for C, it watches it being compiled) and saves it as a database. `go build -a` recompiles every file, so CodeQL sees the C code.
- `database analyze` runs the queries and saves the results as SARIF. The `security-and-quality` suite contains all the `security-extended` queries that GitHub runs, plus code-quality queries.
- `database interpret-results` writes the same results as a CSV table.

Delete the databases afterwards: `rm -rf /tmp/codeql_db_go /tmp/codeql_db_cpp`.

## Read the results

### govulncheck

The output has up to three parts per module:

| Part | Meaning | What to do |
|---|---|---|
| `=== Symbol Results ===` | The code calls a vulnerable function | Fix it: update the dependency |
| `=== Package Results ===` | The code imports a vulnerable package but doesn't call the vulnerable function | Update when convenient |
| `=== Module Results ===` | A dependency has an advisory in a part the code doesn't use | Low priority |

Each finding shows the advisory ID (with a link to pkg.go.dev), the version in use ("Found in") and the first fixed version ("Fixed in"). Standard-library findings depend on the Go version that builds the application, so check them with the Go version your users build with.

### OSV-Scanner

The `Total ...` line counts the advisories the default scan reports: those in code that's called, and those whose call analysis couldn't run. Check the log for analysis errors before treating an advisory as called. By default, OSV-Scanner hides advisories for code that isn't called; with `--all-vulns` they appear in a table under "Uncalled vulnerabilities", with the advisory, its CVSS score, the package, the version in use, the fixed version and the `go.mod` it came from.

### gosec

```text
[example.go:42] - G115 (CWE-190): integer overflow conversion uint64 -> int64 (Confidence: MEDIUM, Severity: HIGH)
```

That's the file and line, the gosec rule (G115, listed in the [gosec README](https://github.com/securego/gosec#available-rules)), the weakness class from the [CWE list](https://cwe.mitre.org/), and how sure gosec is. A gosec warning is a hint, not a finding: check whether the value can really go wrong at that line. Most warnings in rueidis are integer conversions in generated code, which are expected.

### staticcheck and go vet

Both print one line per problem as `file:line:column: message (check)`; the [checks page](https://staticcheck.dev/docs/checks/) explains each check. rueidis's CI ignores staticcheck lines from `_test.go` files. `go vet` prints nothing when the code is clean.

### CodeQL

The CSV has one row per result: rule name, description, severity, message, file and position. To jump from each result to the code, open the SARIF file in VS Code with the [SARIF Viewer](https://marketplace.visualstudio.com/items?itemName=MS-SarifVSCode.sarif-viewer) extension.

## Fuzzing

A fuzz test calls one function with random input, millions of times, and reports any crash. It's built into Go: you give it a few normal inputs (seeds), Go keeps changing them, keeps the inputs that reach new code, and saves any input that crashes the function. Fuzz tests fit best for code that parses data the client doesn't control, such as server replies. For example:

```go
// fuzz_parseurl_test.go, in the root of the repository
package rueidis_test

import (
	"testing"

	"github.com/redis/rueidis"
)

func FuzzParseURL(f *testing.F) {
	f.Add("redis://user:pass@localhost:6379/0") // a seed
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = rueidis.ParseURL(s) // must not panic, whatever s is
	})
}
```

```sh
# run every fuzz test once per seed, like a normal test (about a second)
go test -run '^Fuzz' -v .

# fuzz one test for 2 minutes on 4 CPU cores
go test -run '^$' -fuzz '^FuzzParseURL$' -fuzztime 120s -parallel 4 .

# for tests that may allocate a lot, cap the memory so a huge allocation fails at once
(ulimit -v 8000000; go test -run '^$' -fuzz '^FuzzParseURL$' -fuzztime 120s -parallel 4 .)
```

- `-run '^$'` skips the normal tests, and `-fuzz` must match exactly one fuzz test.
- When a test finds a crash, it prints `--- FAIL`, the panic and its stack trace, and saves the input under `testdata/fuzz/<FuzzTestName>/`. Re-run just that input with `go test -run '^FuzzParseURL/<id>$' -v .`.
- A plain `go test` runs the seeds and every saved input, so a saved crasher keeps failing until the bug is fixed, and then works as a regression test.
- `fuzzing process hung or terminated unexpectedly` means the process died before it could print the error, for example because it ran out of memory. Re-running the saved input shows the error.

## End-to-end checks against a fake server

Some behaviour only shows up through a real connection: what the client does when a server sends an unexpected reply, a redirect or a broken topology. To check it end to end:

1. Start a small fake server in the test (`net.Listen("tcp", "127.0.0.1:0")`) that answers each command with a scripted RESP reply.
2. Point a normal client at it with `rueidis.NewClient` and use only the public API, the way an application would.
3. Run each scenario in its own child process (re-run the test binary with an environment variable that selects the scenario). A panic in one of rueidis's own goroutines can't be recovered and ends the process, so this is the only way to tell a crash from an error. The parent test then reads the child's exit status and output.
4. Run a control scenario with normal replies next to each one, to show the setup itself works.

Don't run a plain `go test ./...` for this: many of rueidis's own tests need the servers from `docker-compose.yml`.
