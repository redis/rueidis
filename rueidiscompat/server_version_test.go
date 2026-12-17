package rueidiscompat

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The suite runs against Valkey and Redis servers of different versions: in
// CI the RESP3 adapter talks to Redis Stack 7.4 and the RESP2 adapter to
// Redis 5, while local runs often use one Valkey version everywhere. Specs for
// newer commands therefore check the server version instead of the resp3 flag.

// serverAtLeast reports whether the server behind adapter is Valkey valkeyMin
// or later, or Redis redisMin or later. An empty minimum means that engine
// does not support the feature at all.
func serverAtLeast(adapter Cmdable, valkeyMin, redisMin string) bool {
	GinkgoHelper()
	engine, version := serverVersion(adapter)
	return engineAtLeast(engine, version, valkeyMin, redisMin)
}

func engineAtLeast(engine, version, valkeyMin, redisMin string) bool {
	GinkgoHelper()
	minVer := redisMin
	if engine == "valkey" {
		minVer = valkeyMin
	}
	if minVer == "" {
		return false
	}
	ok, err := versionAtLeast(version, minVer)
	Expect(err).NotTo(HaveOccurred())
	return ok
}

// skipBeforeServerVersion skips the running spec unless serverAtLeast holds.
// what names the command or option in the skip message.
func skipBeforeServerVersion(adapter Cmdable, valkeyMin, redisMin, what string) {
	GinkgoHelper()
	engine, version := serverVersion(adapter)
	if engineAtLeast(engine, version, valkeyMin, redisMin) {
		return
	}
	need := []string{}
	if valkeyMin != "" {
		need = append(need, "Valkey "+valkeyMin)
	}
	if redisMin != "" {
		need = append(need, "Redis "+redisMin)
	}
	Skip(fmt.Sprintf("%s needs %s; the server is %s %s", what, strings.Join(need, " or "), engine, version))
}

func serverVersion(adapter Cmdable) (engine, version string) {
	GinkgoHelper()
	info, err := adapter.Info(ctx, "server").Result()
	Expect(err).NotTo(HaveOccurred())
	return parseServerVersion(info)
}

// parseServerVersion reads the engine and version from INFO server. Valkey
// reports valkey_version next to a fixed redis_version kept for compatibility.
func parseServerVersion(info string) (engine, version string) {
	engine = "redis"
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "valkey_version:"); ok {
			return "valkey", v
		}
		if v, ok := strings.CutPrefix(line, "redis_version:"); ok {
			version = v
		}
		if line == "server_name:valkey" {
			engine = "valkey"
		}
	}
	return engine, version
}

func parseVersionParts(raw string) ([]int, error) {
	if raw == "" {
		return nil, fmt.Errorf("empty version")
	}
	parts := strings.Split(raw, ".")
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid version %q", raw)
		}
		nums[i] = n
	}
	return nums, nil
}

// versionAtLeast compares dotted versions numerically, so 9.10 is newer than 9.9.
// Pre-release/build suffixes on the server version (e.g. "9.1.0-rc1") are stripped;
// all components of both versions are validated up front so a mistyped gate always fails.
func versionAtLeast(version, minVer string) (bool, error) {
	m, err := parseVersionParts(minVer)
	if err != nil {
		return false, fmt.Errorf("invalid minimum version %q: %w", minVer, err)
	}
	vCore, _, _ := strings.Cut(version, "-")
	vCore, _, _ = strings.Cut(vCore, "+")
	v, err := parseVersionParts(vCore)
	if err != nil {
		return false, fmt.Errorf("invalid server version %q: %w", version, err)
	}
	for i, b := range m {
		var a int
		if i < len(v) {
			a = v[i]
		}
		if a != b {
			return a > b, nil
		}
	}
	return true, nil
}

func TestParseServerVersion(t *testing.T) {
	for _, c := range []struct {
		info, engine, version string
	}{
		{"# Server\r\nredis_version:7.2.4\r\nserver_name:valkey\r\nvalkey_version:9.1.3\r\n", "valkey", "9.1.3"},
		{"# Server\r\nredis_version:7.2.5\r\nserver_name:valkey\r\n", "valkey", "7.2.5"},
		{"# Server\r\nredis_version:7.4.0\r\nredis_git_sha1:00000000\r\n", "redis", "7.4.0"},
	} {
		engine, version := parseServerVersion(c.info)
		if engine != c.engine || version != c.version {
			t.Errorf("parseServerVersion(%q) = %s %s, want %s %s", c.info, engine, version, c.engine, c.version)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, c := range []struct {
		version, minVer string
		want            bool
		wantErr         bool
	}{
		{"9.1.3", "9.1", true, false},
		{"9.1.0", "9.1", true, false},
		{"9.1.0-rc1", "9.1", true, false},
		{"9.1.0+build1", "9.1", true, false},
		{"8.0.12", "9.1", false, false},
		{"9.10.0", "9.9", true, false},
		{"7.4.0", "8.0", false, false},
		{"5.0.14", "6.2", false, false},
		{"255.255.255", "9.1", true, false},
		{"9.1.3", "v9.0", false, true},
		{"8.0.12", "7.x.0", false, true},
		{"8.0.12", "9.x.0", false, true},
		{"8.x.12", "7.0", false, true},
		{"9.1.3", "", false, true},
		{"", "9.1", false, true},
		{"9.1.3", "9.-1", false, true},
		{"bad", "9.1", false, true},
	} {
		got, err := versionAtLeast(c.version, c.minVer)
		if (err != nil) != c.wantErr {
			t.Errorf("versionAtLeast(%q, %q) err = %v, wantErr %v", c.version, c.minVer, err, c.wantErr)
			continue
		}
		if got != c.want {
			t.Errorf("versionAtLeast(%q, %q) = %v, want %v", c.version, c.minVer, got, c.want)
		}
	}
}
