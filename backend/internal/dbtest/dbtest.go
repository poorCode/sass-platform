// Package dbtest centralises the connection addresses used by the integration
// test stack (backend/docker-compose.test.yml). Tests read TEST_DATABASE_URL
// and TEST_REDIS_ADDR and fall back to the Compose defaults for local runs.
package dbtest

import "os"

const (
	// DefaultDatabaseURL matches backend/docker-compose.test.yml.
	DefaultDatabaseURL = "postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable"
	// DefaultRedisAddr matches backend/docker-compose.test.yml.
	DefaultRedisAddr = "127.0.0.1:16379"
)

// DatabaseURL returns TEST_DATABASE_URL or the Compose default.
func DatabaseURL() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return DefaultDatabaseURL
}

// RedisAddr returns TEST_REDIS_ADDR or the Compose default.
func RedisAddr() string {
	if v := os.Getenv("TEST_REDIS_ADDR"); v != "" {
		return v
	}
	return DefaultRedisAddr
}
