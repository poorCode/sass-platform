package ratelimit

import "github.com/zeromicro/go-zero/core/stores/redis"

// Script objects run with EVALSHA and transparently fall back to EVAL on
// NOSCRIPT (go-redis Script.Run), so multiple gateway instances sharing Redis
// never fail after a Redis restart.
var (
	acquireScriptObj   = redis.NewScript(acquireScript)
	releaseScriptObj   = redis.NewScript(releaseScript)
	heartbeatScriptObj = redis.NewScript(heartbeatScript)
)
