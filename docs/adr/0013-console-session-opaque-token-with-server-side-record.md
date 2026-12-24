# 控制台会话用不透明令牌 + 服务端会话记录，不用 JWT

控制台登录后签发 256-bit 随机不透明会话令牌，存 `HttpOnly; Secure; SameSite=Lax` 的 `__Host-` 前缀 cookie；服务端只存 `SHA-256(token)` 的 `sessions` 记录（`user_id`、`current_org_id`、`idle_expires_at` 2h、`absolute_expires_at` 12h、`revoked_at`）。每次请求校验并在活动时滑动续期；登出、改密码、账号停用、被移出 Org 时撤销会话。Redis 存热路径副本，PG 为持久记录；不用 JWT 做控制台会话。

## Considered Options

- **JWT 访问令牌 + refresh token（go-zero `rest.WithJwt`）**：无状态、go-zero 现成，但访问令牌在过期前无法即时撤销（禁用账号/移除成员/改密码有窗口），需要额外黑名单或短 TTL 换发。未采用。
- **不透明 token 只存 Redis 不落库**：写入更少，但 Redis 数据丢失会丢全部会话、无法审计与对账。未采用。

## Consequences

- 每个控制台请求多一次 Redis 读（不可用回源 PG）；可接受。
- 会话撤销是同步的（删会话即可）；改密码/禁用/移除成员的撤销逻辑必须集中在一处。
- 扩展（SSO/2FA）只需在登录成功处统一建会话，不动会话层语义。