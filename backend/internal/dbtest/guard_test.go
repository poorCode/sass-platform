package dbtest_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoBareRedisClientInTests guards the shared-Redis convention: test
// binaries build their Redis clients with dbtest.Redis / dbtest.RedisAt /
// dbtest.RedisFromConf, whose connect-time ping is skipped (NonBlock) and
// timeout raised. A bare redis.MustNewRedis pings with go-zero's 1s default
// and flakes whenever many tests connect to the shared Redis at once.
//
// The needle is assembled from parts so this file does not match itself.
func TestNoBareRedisClientInTests(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	needle := "redis." + "MustNewRedis("
	var violations []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".ai-context" || name == "web" || name == "deploy" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if strings.Contains(string(b), needle) {
			rel, _ := filepath.Rel(root, path)
			violations = append(violations, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk backend: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("tests must use dbtest.Redis/RedisAt/RedisFromConf instead of %s:\n  %s",
			needle, strings.Join(violations, "\n  "))
	}
}
