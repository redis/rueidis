# rueidisgcp: Google Cloud Memorystore Integration for rueidis

[![Go Reference](https://pkg.go.dev/badge/github.com/redis/rueidis/rueidisgcp.svg)](https://pkg.go.dev/github.com/redis/rueidis/rueidisgcp)

`rueidisgcp` is the official Google Cloud sub-module for [`rueidis`](https://github.com/redis/rueidis), integrating it with **Google Cloud Memorystore for Valkey**.

---

## 1. Native Google Cloud IAM Authentication

`rueidisgcp` connects rueidis to Memorystore for Valkey with IAM authentication instead of a password. `rueidisgcp.NewClient` takes the same `rueidis.ClientOption` as `rueidis.NewClient`, as `rueidisotel.NewClient` does, fills in Memorystore-friendly defaults, and adds IAM credentials: `WithDefaultIAM()` uses Application Default Credentials (ADC), and `WithIAMOptions` lets you choose the token source, username and refresh settings. For instances with Token Auth, `WithTokenAuth` adds the auth token instead.

### 1.1 Features

* **The rueidis way:** pass any `rueidis.ClientOption`, with as many addresses as you need in `InitAddress` and `Standalone.ReplicaAddress`.
* **IAM authentication:** OAuth2 access tokens from ADC (GKE Workload Identity, the metadata server, or a service account key in `GOOGLE_APPLICATION_CREDENTIALS`), or from your own `oauth2.TokenSource`.
* **Service account impersonation:** `ImpersonateSA`, with optional `Delegates`, gets the tokens for another service account through ADC, for example one that can reach an instance in another project.
* **IAM backend errors:** Memorystore answers `ERR_IAM_EXHAUSTED` when its IAM backend is over quota, and `ERR_IAM_OTHER` for an invalid username or a transient IAM backend error; Google recommends retrying them with exponential backoff, `ERR_IAM_OTHER` once the username is valid. `NewClient` retries those errors while connecting, with exponential backoff, and after such an error new connections wait before dialing.
* **ACL policies:** when an ACL rule refuses the `CLIENT TRACKING` that rueidis sends on new connections, `NewClient`'s error says so (see 1.8).
* **Token Auth:** for instances with Token Auth, the auth token comes from Secret Manager (recommended), a fixed value or your own source. Secret Manager and your own source are re-read regularly, so a rotated token reaches live connections.
* **Token rotation on live connections:** connections re-AUTH with a new token before the old one expires, spread out so they don't all re-AUTH at once.
* **Refresh failure tolerance:** if a refresh fails, live connections keep the last valid token, and `OnCredentialError` reports the error.
* **Bounded setup and token fetches:** `ctx` bounds setup, and every token fetch is capped by `FetchTimeout`.
* **Memorystore defaults:** retry backoff with jitter, regular cluster topology refresh through the discovery endpoint, and reads sent to the reader endpoint. Timeouts stay rueidis's.
* **Memorystore's command limits:** Memorystore blocks the commands that change the server configuration, persistence or lifecycle, and answers them with `NOPERM`, which `rueidis.IsRedisNoPerm` recognizes. A `ClientOption.SelectDB` the instance doesn't have fails `NewClient` with an error that says why.
* **Works with other rueidis modules:** `rueidislock`, `rueidislimiter`, `rueidisaside` and `rueidisotel`.
* **No new dependencies for rueidis:** the Google Cloud dependencies stay in this sub-module.

### 1.2 Installation

```bash
go get github.com/redis/rueidis/rueidisgcp
```

### 1.3 Quickstart

#### Connect with Default IAM (Cluster Mode)

```go
package main

import (
	"context"
	"log"

	"github.com/redis/rueidis"
	"github.com/redis/rueidis/rueidisgcp"
)

func main() {
	ctx := context.Background()

	// IAM access tokens from Application Default Credentials (ADC) or GKE Workload Identity:
	client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
		InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
	}, rueidisgcp.WithDefaultIAM())
	if err != nil {
		log.Fatalf("Failed to connect to Memorystore: %v", err)
	}
	defer client.Close()

	// Execute Valkey commands normally - tokens are refreshed in the background:
	err = client.Do(ctx, client.B().Set().Key("mykey").Value("myval").Build()).Error()
	if err != nil {
		log.Fatalf("SET failed: %v", err)
	}
}
```

`InitAddress` holds the discovery endpoint of a cluster-mode instance, or the primary endpoint of a cluster-disabled instance; rueidis detects which one it is when it connects. Any other `rueidis.ClientOption` field works as with `rueidis.NewClient`.

#### Cluster Mode Disabled with a Reader Endpoint

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.2:6379"},                                         // primary endpoint
	Standalone:  rueidis.StandaloneOption{ReplicaAddress: []string{"10.0.0.3:6379"}}, // reader endpoint
}, rueidisgcp.WithDefaultIAM())
```

Read-only commands that don't block go to the reader endpoint. Leave out `Standalone.ReplicaAddress` for an instance without replicas.

#### Connect with Custom IAM Options

`WithDefaultIAM()` is `WithIAMOptions(rueidisgcp.IAMAuthOptions{})`: ADC with every default. Pass `WithIAMOptions` to change any of them:

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.15:6379"},
}, rueidisgcp.WithIAMOptions(rueidisgcp.IAMAuthOptions{
	CustomTokenSource: tokenSource, // any oauth2.TokenSource instead of ADC
	OnCredentialError: func(err error) { log.Printf("IAM token refresh failed, keeping the last token: %v", err) },
	MaxAuthPerSecond:  50, // pace AUTHs when many connections reconnect at once
}))
```

| `IAMAuthOptions` field   | Default                                                                | Meaning                                                                                                  |
| :------------------------- | :--------------------------------------------------------------------- | :------------------------------------------------------------------------------------------------------- |
| `CustomTokenSource`      | ADC                                                                    | Where access tokens come from                                                                            |
| `Username`               | `ClientOption.Username`, else `"default"` (`DefaultIAMUsername`) | The AUTH username                                                                                        |
| `Scopes`                 | `cloud-platform` (`DefaultCloudPlatformScope`)                     | OAuth2 scopes requested from ADC; not used with `CustomTokenSource`                                    |
| `ImpersonateSA`          | none                                                                   | A service account for ADC to impersonate: the tokens are issued for it, with `Scopes`                    |
| `Delegates`              | none                                                                   | Delegation chain for `ImpersonateSA`                                                                   |
| `RefreshBuffer`          | 3m45s (`DefaultRefreshBuffer`)                                       | How long before expiry a token is replaced; live connections re-AUTH in the first half of that window    |
| `FetchTimeout`           | 10s (`DefaultTokenFetchTimeout`)                                     | Cap on one token fetch; zero or negative means the default                                               |
| `DisableProactiveReauth` | `false`                                                              | When true, live connections aren't re-AUTHed; every new connection still gets a fresh token              |
| `MaxAuthPerSecond`       | 0 (off)                                                                | Limits how many AUTHs the client sends per second; N connections at once wait up to about N/rate seconds |
| `OnCredentialError`      | none                                                                   | Receives token fetch errors while live connections keep the last valid token                             |

#### Use Another Identity

Impersonate a service account, for example one that can reach an instance in another project:

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{InitAddress: []string{"10.0.0.15:6379"}},
	rueidisgcp.WithIAMOptions(rueidisgcp.IAMAuthOptions{
		ImpersonateSA: "memorystore-reader@database-project.iam.gserviceaccount.com",
	}),
)
```

ADC impersonates the account with [`impersonate.CredentialsTokenSource`](https://pkg.go.dev/google.golang.org/api/impersonate#CredentialsTokenSource), so it needs `roles/iam.serviceAccountTokenCreator` on the impersonated account, and the impersonated account needs `roles/memorystore.dbConnectionUser`. The tokens last an hour and are renewed like ADC's (see 1.5). A denied impersonation fails `NewClient`, at its first token request.

For other credentials, such as a service account key that isn't ADC's, pass their token source as `CustomTokenSource`, which takes precedence over `ImpersonateSA`. To impersonate with such credentials, pass an `impersonate.CredentialsTokenSource` built with `option.WithTokenSource` and their token source.

```go
key, err := os.ReadFile("/secrets/valkey-client.json")
if err != nil {
	log.Fatal(err)
}
creds, err := google.CredentialsFromJSONWithType(ctx, key, google.ServiceAccount, rueidisgcp.DefaultCloudPlatformScope)
if err != nil {
	log.Fatal(err)
}
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{InitAddress: []string{"10.0.0.15:6379"}},
	rueidisgcp.WithIAMOptions(rueidisgcp.IAMAuthOptions{CustomTokenSource: creds.TokenSource}))
```

#### Connect with Token Auth

For an instance whose authorization mode is Token Auth, use `WithTokenAuth` instead of the IAM options. Memorystore issues the auth tokens for the instance's token auth users; keep the token in Secret Manager and point `SecretVersion` at it:

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
}, rueidisgcp.WithTokenAuth(rueidisgcp.TokenAuthOptions{
	SecretVersion:     "projects/my-project/secrets/valkey-token/versions/latest",
	OnCredentialError: func(err error) { log.Printf("token re-read failed, keeping the last token: %v", err) },
}))
```

| `TokenAuthOptions` field | Default                                        | Meaning                                                                                                                                                                |
| :----------------------- | :--------------------------------------------- | :--------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `SecretVersion`          | none                                           | Secret Manager secret version that holds the token, global or regional (`projects/P/locations/L/...`), read with ADC. Use `versions/latest` so a rotation is picked up |
| `Token`                  | none                                           | A fixed token, for local development; it can't follow a rotation                                                                                                       |
| `Source`                 | none                                           | Your own reader, for example for another Secret Manager endpoint or other credentials; takes precedence over `SecretVersion` and `Token`                               |
| `Username`               | `ClientOption.Username`, else the default user | The token auth user (`AUTH <user> <token>`); empty sends `AUTH default <token>`                                                                                        |
| `ReloadInterval`         | 5m (`DefaultTokenReloadInterval`)              | How often live connections re-AUTH with the current token; the token is read at most once per half interval. At least 1s; negative, or zero with `Token`, turns it off |
| `OnCredentialError`      | none                                           | Receives token read errors while live connections keep the last token read successfully                                                                                |

Set exactly one source. `WithTokenAuth` can't be combined with `WithIAMOptions` or `WithDefaultIAM`.

#### Use rueidis.NewClient Directly

`NewIAMTokenProvider` builds the IAM token provider on its own. Its `AuthCredentialsFn()` plugs into `rueidis.ClientOption`:

```go
provider, err := rueidisgcp.NewIAMTokenProvider(ctx, rueidisgcp.IAMAuthOptions{})
if err != nil {
	log.Fatal(err)
}
client, err := rueidis.NewClient(rueidis.ClientOption{
	InitAddress:       []string{"10.0.0.15:6379"},
	AuthCredentialsFn: provider.AuthCredentialsFn(),
})
```

This skips the Memorystore defaults; `rueidisgcp.ResolveClientOption` returns a `rueidis.ClientOption` with the defaults, the credentials and, with an IAM option, the dial gate (see 1.6). A client built from it skips `NewClient`'s retries while connecting, its `CLIENT TRACKING` hint, and its `SelectDB` hint (see 1.9). `provider.Token(ctx)` returns the current access token, for example to check that ADC works.

#### Use with Other rueidis Modules

```go
// rueidislock, rueidislimiter and rueidisaside build their client through ClientBuilder:
locker, err := rueidislock.NewLocker(rueidislock.LockerOption{
	ClientOption: rueidis.ClientOption{InitAddress: []string{"10.0.0.15:6379"}},
	ClientBuilder: func(option rueidis.ClientOption) (rueidis.Client, error) {
		return rueidisgcp.NewClient(ctx, option, rueidisgcp.WithDefaultIAM())
	},
})

// rueidisotel builds the client itself, so pass it the ClientOption rueidisgcp prepared:
option, err := rueidisgcp.ResolveClientOption(ctx, rueidis.ClientOption{InitAddress: []string{"10.0.0.15:6379"}},
	rueidisgcp.WithDefaultIAM())
if err != nil {
	log.Fatal(err) // the credential setup failed: don't build a client from the empty option
}
client, err := rueidisotel.NewClient(option)
```

### 1.4 Defaults

`NewClient` and `ResolveClientOption` fill these into the `rueidis.ClientOption` fields you leave at zero:

| Field              | Default                                                                                                                                                                                                                                                                                    |
| :----------------- | :----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `RetryDelay`     | Exponential backoff with full jitter, up to 2s; stops after 20 retries                                                                                                                                                                                                                     |
| `ClusterOption`  | `ShardsRefreshInterval` 10s, `PreferInitAddressRefresh` on and `PreferClusterShards` on, so every 10s the client reads the cluster topology from the discovery endpoint with `CLUSTER SHARDS`. Used only if you set none of the three. Other `ClusterOption` fields, such as `MaxMovedRedirections`, don't affect this |
| `SendToReplicas` | Read-only commands that don't block go to the replicas; set only with `Standalone.ReplicaAddress`                                                                                                                                                                                        |
| `DialCtxFn`      | After a dial to an address fails, new dials to it fail at once with the same error for a random time: up to 50ms after the first failure, doubling with each failure in a row, up to 1s. A successful dial resets it, and so does a minute without dials there. A node that comes back at the same address can wait up to 1s for its first dial. The addresses in `InitAddress` and `Standalone.ReplicaAddress` (the discovery, primary and reader endpoints) are dialed as usual, without the wait. Set only when you set neither `DialCtxFn` nor `DialFn` |
| `DialCtxFn` (with an IAM option) | Wrapped by the dial gate (see 1.6); the `DialCtxFn` above, or your own `DialCtxFn` or `DialFn`, still does the dialing |

The cluster settings are left out when `Standalone.ReplicaAddress` is set. rueidis ignores them when it ends up with a single-node client.

If you set any of the three yourself, rueidisgcp sets none of them, and the ones you leave out stay off. This is because rueidisgcp can't tell a `false` you set from one you left out. For example, with only `ClusterOption{PreferClusterShards: true}`, the client doesn't refresh the topology every 10s and doesn't read it from the discovery endpoint. To change one of the three, set all three:

```go
option.ClusterOption = rueidis.ClusterOption{
	ShardsRefreshInterval:    30 * time.Second, // changed from 10s
	PreferInitAddressRefresh: true,
	PreferClusterShards:      true,
}
```

To turn all three off, take the option that `ResolveClientOption` returns, set the three to zero, and build the client with `rueidis.NewClient`:

```go
opt, err := rueidisgcp.ResolveClientOption(ctx, option)
if err != nil {
	return err
}
opt.ClusterOption.ShardsRefreshInterval = 0
opt.ClusterOption.PreferInitAddressRefresh = false
opt.ClusterOption.PreferClusterShards = false
client, err := rueidis.NewClient(opt)
```

Each of these follows Google's [Valkey client best practices](https://docs.cloud.google.com/memorystore/docs/valkey/general-best-practices#valkey_client_best_practices): reconnect with exponential backoff and jitter, discover nodes through the discovery endpoint with `CLUSTER SHARDS`, refresh the topology periodically, and read from the reader endpoint. Timeouts are not changed: `Dialer.Timeout`, `Dialer.KeepAlive` and `ConnWriteTimeout` keep rueidis's defaults (5s, 1s and 10s).

### 1.5 Token Refresh and Failures

* **When tokens are refreshed.** A token is replaced `RefreshBuffer` (3m45s) before it expires. Live connections re-AUTH with the new token at a random time in the first half of that window, so they don't all re-AUTH in the same second. `DisableProactiveReauth` turns this off; new connections still get a fresh token.
* **Why 3m45s.** It is the margin Google's own auth library uses ([`defaultExpiryDelta` in `cloud.google.com/go/auth`](https://github.com/googleapis/google-cloud-go/blob/auth/v0.24.0/auth/auth.go#L47-L49)): the metadata server can keep handing out the old token until 4 minutes before it expires, so asking earlier could get the same token again. rueidisgcp passes the same margin to Application Default Credentials (`EarlyTokenRefresh`), so their own token cache renews at the same point. The Go OAuth2 library applies it only to metadata-server credentials.
* **Impersonated tokens** (`ImpersonateSA`) last an hour and are renewed the same way, `RefreshBuffer` before they expire.
* **Custom token sources.** rueidisgcp asks for a new token once the current one has less than `RefreshBuffer` left. A `CustomTokenSource` that caches tokens must hand out a new one by then; otherwise live connections re-AUTH with the old token.
* **When a refresh fails.** Live connections keep the last valid token, and the refresh is retried about every 30 seconds. `OnCredentialError` receives each error. If the last token expires before a refresh succeeds, live connections stay authenticated (their re-AUTH is skipped), but new connections fail with `NOAUTH` until a token can be fetched again. Those `NOAUTH` errors go to the commands that opened the connections, not to `OnCredentialError`. With `DisableProactiveReauth`, an expired token isn't handed out at all: new connections fail with the token fetch error itself (`rueidisgcp: token acquisition failed: …`), not `NOAUTH`, and `OnCredentialError` isn't called. The same happens before the first fetch has succeeded.
* **Token fetches are capped.** Each fetch waits at most `FetchTimeout` (10s); a fetch that times out counts as a failed one. While a timed-out fetch is still hanging, the next fetches fail at once instead of waiting another `FetchTimeout`, and a new fetch is tried after 3×`FetchTimeout`.
* **A rejected re-AUTH doesn't close the connection.** If Memorystore rejects the re-AUTH of a live connection (for example with `ERR_IAM_EXHAUSTED`), rueidis ignores the reply and the connection keeps the login it already has. New connections still need a token that Memorystore accepts.

#### Token Auth

* **How a rotated token reaches clients.** Each live connection re-AUTHs with the current token every `ReloadInterval` (5m by default, minus up to 10% so connections spread out). The token is read from its source at most once per half interval, however many connections ask. So with `versions/latest`, a new secret version reaches every live connection within about 1.5 × `ReloadInterval`.
* **Rotating safely.** This applies when a re-read picks up the new token: `Source`, or a `SecretVersion` ending in `versions/latest`, with reloading on. A token auth user can have at most two auth tokens, so delete the old token at the end of each rotation. Create the new token, add it as a new version of the secret, and check that a newly started client logs in with it. Then wait at least 2 × `ReloadInterval` (10 minutes with the default) so live connections re-AUTH with it, and check that no client reported a read error to `OnCredentialError` in that time: a client whose reads fail may still use the old token. Only then delete the old token. New connections can't log in with a deleted token; a live connection whose re-AUTH is rejected keeps the login it already has, because rueidis ignores the reply. With a fixed `Token`, a `SecretVersion` pinned to a number such as `versions/3`, or reloading off, point the clients at the new token and restart them before deleting the old one. To switch at once, for example after deleting a leaked token, restart the clients so they read the new token immediately.
* **When a read fails.** Connections keep the last token read successfully, and `OnCredentialError` receives each error. Until a read works again, live connections re-AUTH within 30 seconds instead of every `ReloadInterval`, so the read is retried within 30 seconds and the token it gets reaches them soon after. A failed read never closes a connection.
* **Token reads are capped.** Reads while connecting or re-authenticating stop after 5 seconds, even when a `Source` ignores its `ctx`; a busy or unreachable Secret Manager is retried within that time. The first read stops when `NewClient`'s `ctx` ends, and after 15 seconds at most.
* **How the secret is read.** `SecretVersion` is read with the Secret Manager client library ([AccessSecretVersion](https://docs.cloud.google.com/secret-manager/docs/access-secret-version)), at `secretmanager.googleapis.com`, or `secretmanager.LOCATION.rep.googleapis.com` for a regional secret, with Application Default Credentials. The library retries a busy or unreachable API by itself, within the read's deadline; other errors, such as a missing permission, are returned at once. For another endpoint or other credentials, use `Source`.

### 1.6 Contexts and Setup Failures

* **`NewClient`'s `ctx` bounds setup only.** Setup has two steps: credential discovery (with Token Auth, the first token read), then connecting with its retries. Each step stops when `ctx` is cancelled or its deadline passes, and after 15 seconds at most: a later deadline doesn't extend either step. `ctx` is checked between connection attempts, so an attempt already under way isn't interrupted; it ends by rueidis's own timeouts (`Dialer.Timeout`, 5s by default), and `NewClient` can still return a client shortly after `ctx` ends. Token refreshes never use `ctx`, because they run for the life of the client.
* **IAM backend errors are retried while connecting.** `ERR_IAM_EXHAUSTED` and `ERR_IAM_OTHER` during the connection handshake are retried with exponential backoff (250ms doubling, up to 10s between attempts); the final error keeps Memorystore's reply. Memorystore also answers an invalid username with `ERR_IAM_OTHER`, so for a username other than `"default"` (or none), `NewClient` gives up after 3 attempts that got `ERR_IAM_OTHER`, with an error that says to check the username (see 1.8). The same goes for credentials set on the `ClientOption`, such as the ones `ResolveClientOption` returns.
* **Re-dials wait after IAM errors.** After Memorystore rejects a new connection with `ERR_IAM_*`, the next connections wait with the same backoff before dialing, so re-dials don't add to the load that caused the error. Connections dialed together, which are rejected together, count as one step of the backoff. This dial gate comes with `WithIAMOptions` or `WithDefaultIAM`, and stays in the option `ResolveClientOption` returns; credentials you set on the `ClientOption` yourself don't get it. It wraps `ClientOption.DialCtxFn`, and only applies after the client has connected once.
* **Setup needs working credentials.** rueidis connects and authenticates while it builds the client, so missing ADC fails `NewClient` immediately, with the underlying error. Without ADC, pass a token source in `IAMAuthOptions.CustomTokenSource`. With Token Auth, `NewClient` reads the token once before connecting, so a missing secret or permission fails it right away.
* **`InitAddress` is required.** `NewClient` and `ResolveClientOption` return an error without it.
* **Credentials on the `ClientOption`** (`Password` or `AuthCredentialsFn`) are used as is; passing them together with `WithIAMOptions`, `WithDefaultIAM` or `WithTokenAuth` is an error. With one of those options, `ClientOption.Username` is the username it sends unless `IAMAuthOptions.Username` or `TokenAuthOptions.Username` sets one; if both are set, they must match.
* **`ClientOption.SelectDB` must be a database the instance has.** Otherwise `NewClient` fails with an error that says how an instance gets its databases; see 1.9.

### 1.7 Required Roles

| Mechanism     | Role                                                                                  |
| :------------ | :------------------------------------------------------------------------------------ |
| IAM Auth      | `roles/memorystore.dbConnectionUser` (`memorystore.instances.connect`)                |
| Impersonation | `roles/iam.serviceAccountTokenCreator` on the impersonated account                    |
| Token Auth    | `roles/secretmanager.secretAccessor` on the token's secret, with `SecretVersion` only |

Grant `roles/memorystore.dbConnectionUser` to the identity behind the access tokens: the ADC identity, or the identity of `IAMAuthOptions.CustomTokenSource` when you set one. With `ImpersonateSA`, grant it to the impersonated account instead, and give the ADC identity `roles/iam.serviceAccountTokenCreator` on that account. With `Delegates`, the ADC identity needs that role on the first service account in the chain, each one on the next, and the last one on the impersonated account. The impersonated tokens come from the IAM Service Account Credentials API (`generateAccessToken`) over HTTPS, so the ADC identity needs the `cloud-platform` scope, which a Compute Engine VM must have as an access scope. With Token Auth the token itself is the credential, so connecting needs no Memorystore role; the Secret Manager role goes to the ADC identity.

### 1.8 IAM Username and ACL Policies

Memorystore accepts the IAM username `"default"` or the IAM principal's email address; with `ImpersonateSA`, the principal is the impersonated account. `"default"` works with any principal, so rueidisgcp sends it unless you set `IAMAuthOptions.Username` or `ClientOption.Username`. Memorystore answers another username with `ERR_IAM_OTHER`, so `NewClient` gives up after 3 attempts that got it (see 1.6).

With an ACL policy, Memorystore matches its rules to the IAM principal that authenticates; Google recommends principal emails as the rules' usernames, and a principal without a rule gets the `default` user's permissions. A rule must also allow what rueidis sends besides the application's commands: `client|tracking` on every new connection, unless `ClientOption.DisableCache` is set, and on cluster-mode instances `cluster|shards`, to read the topology. Without `client|tracking`, `NewClient` fails with an error that says so. Without `cluster|shards`, rueidis falls back to a single-node client when `InitAddress` has one address, and keys on other shards then fail with `MOVED`.

### 1.9 Command Compatibility

Memorystore for Valkey blocks the commands that change the server configuration, persistence or lifecycle, and answers them with a `NOPERM` error ([Supported and blocked commands](https://docs.cloud.google.com/memorystore/docs/valkey/supported-commands#blocked-commands)). rueidis and rueidisgcp don't send these commands on their own; they reach Memorystore only when your code sends them, for example through `client.B().ConfigSet()` or the `ConfigSet` and `BgSave` methods of `rueidiscompat`. rueidisgcp doesn't stop them before they are sent. The one exception is `ClientOption.ClientNoEvict`: with it, rueidis sends `CLIENT NO-EVICT ON` on every new connection, which Memorystore also blocks, so `NewClient` fails with `NOPERM`. Leave `ClientNoEvict` unset on Memorystore.

| Area                      | Blocked (`NOPERM`)                                                                           | Instead                                                                                                                                                                                                                      |
| :------------------------ | :------------------------------------------------------------------------------------------- | :--------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Engine configuration      | `CONFIG GET`, `CONFIG SET`, `CONFIG REWRITE`, `CONFIG RESETSTAT`; only `CONFIG HELP` works | `gcloud memorystore instances create --engine-configs`, then `gcloud memorystore instances update --update-engine-configs` ([Configure an instance](https://docs.cloud.google.com/memorystore/docs/valkey/configure-instances)) |
| Persistence and lifecycle | `SAVE`, `BGSAVE`, `BGREWRITEAOF`, `LASTSAVE`, `SHUTDOWN`                                     | RDB or AOF persistence ([Persistence overview](https://docs.cloud.google.com/memorystore/docs/valkey/persistence-overview)), and automated or on-demand backups ([About backups](https://docs.cloud.google.com/memorystore/docs/valkey/backups)) |

Google's list also includes `MOVE` and `SWAPDB`, but Memorystore doesn't refuse them with `NOPERM`. A Cluster Mode Disabled instance runs both (checked on Valkey 9.1, maintenance version `MEMORYSTORE_20261008_00_00`). On a Cluster Mode Enabled instance with one database, the Valkey server refuses them itself, with other errors such as `MOVE is not allowed in cluster mode` and `SWAPDB is not allowed in cluster mode`, so `rueidis.IsRedisNoPerm` is false for them. `SELECT` is supported; see `SelectDB` below.

`rueidis.IsRedisNoPerm` tells a `NOPERM` reply from other errors:

```go
err := client.Do(ctx, client.B().ConfigSet().ParameterValue().
	ParameterValue("notify-keyspace-events", "Ex").Build()).Error()
if rueidis.IsRedisNoPerm(err) {
	// Blocked by Memorystore: set notify-keyspace-events with --update-engine-configs instead.
}
```

`NOPERM` is also the reply when an [ACL policy](https://docs.cloud.google.com/memorystore/docs/valkey/use-acl-policies) doesn't allow a command or key, so it doesn't always mean a blocked command.

**`SelectDB`.** rueidis sends `SELECT` on every new connection when `ClientOption.SelectDB` is not 0 (a `/3` path or `?db=3` in a URL given to `rueidis.ParseURL` sets it too). An instance's number of databases is set when it is created ([Supported instance configurations](https://docs.cloud.google.com/memorystore/docs/valkey/supported-instance-configurations#modifiable_configuration_parameters)):

* Cluster Mode Disabled: `databases`, 16 by default, up to 100.
* Cluster Mode Enabled: `cluster-databases`, Valkey 9.0 and later, 1 by default, up to 100. Before 9.0, only database 0.

rueidisgcp can't tell which kind of instance it reaches before connecting, so it leaves `SelectDB` to the instance. With a database the instance doesn't have, `NewClient` fails with `rueidisgcp: the instance has no database 3 (ClientOption.SelectDB); …`, followed by the instance's reply: `SELECT is not allowed in cluster mode` (Cluster Mode Enabled before Valkey 9.0) or `DB index is out of range`. A client built from `ResolveClientOption` fails with the instance's reply alone.

### 1.10 Testing

Run the unit tests with Go's race detector:

```bash
go test -v -race .
```

The unit tests need no cloud access. `TestRefreshTolerance_LiveConnection` also runs against a local Redis on `127.0.0.1:6379` (the repository's `docker compose` setup) and is skipped when none is running. `TestTokenAuth_LiveRotation` rotates a token on that local Redis with an ACL user and a key named for each run, which it deletes afterwards, and checks with `ACL LOG` that no AUTH failed; set `RUEIDISGCP_TEST_ADDR` to use another address. `TestNewClientZoneAwareReads` runs against the local cluster on `127.0.0.1:7001` and is skipped when none is running.

Programs for manual checks live in `examples/`, a separate Go module, so they aren't part of the `rueidisgcp` module. Run them from the `examples` directory, for example `go run ./accelerated_test`:

| Program              | What it does                                                               | Needs                                                                            |
| :------------------- | :------------------------------------------------------------------------- | :------------------------------------------------------------------------------- |
| `test_adc`         | Fetches one IAM access token through ADC and prints its type and expiry    | ADC                                                                              |
| `accelerated_test` | Simulates token rotation with tokens that expire after 10 seconds          | Nothing                                                                          |
| `live_e2e`         | Sends SET/GET traffic to an instance until stopped, across token rotations | ADC, network access to the instance, `MEMORYSTORE_TEST_DISCOVERY_ENDPOINT` set |
| `token_e2e`        | The same with Token Auth, logging each token change and re-read error      | Network access to the instance, `MEMORYSTORE_TEST_DISCOVERY_ENDPOINT` and a token source set (see its package comment) |
| `live_tls`         | Connects over TLS, optionally with IAM, PINGs every node and runs SET/GET   | Network access to an instance with in-transit encryption, and its server CA file |
| `test_impersonation` | Fetches one token for the service account in `RUEIDIS_GCP_IMPERSONATE_SA` and prints its length and expiry | ADC with `roles/iam.serviceAccountTokenCreator` on that account                |
| `iamprobe`         | Shows the `ERR_IAM_*` retries and the dial gate against a local fake server | Nothing                                                                          |

---

## 2. Replica Reads

Besides the reader endpoint routing above, `rueidisgcp` can send the reads of a cluster to replicas in the zone of the caller, and keep the reads of keys the client has just written on the primary.

### 2.1 Zone-Aware Replica Reads (Cluster Mode Enabled)

With `WithZoneAwareReads()`, read-only commands go to a replica in the zone of the caller first, avoiding the latency and the cross-zone network charges of other zones, then to replicas in other zones, and then to the primary:

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
}, rueidisgcp.WithDefaultIAM(), rueidisgcp.WithZoneAwareReads())
```

`WithZoneAwareReads` enables `EnableReplicaAZInfo` and, unless already set, uses the same `SendToReplicas` as with a reader endpoint, and `rueidis.AZAffinityNodeSelector` with the detected zone as `ReadNodeSelector`. If `ReplicaSelector` is set, it picks the replica instead, and `ReadNodeSelector` stays unset: rueidis doesn't take both. `ReplicaOnly`, which sends every command to replicas, is an error. With a reader endpoint, it changes nothing: the reader endpoint, not the client, picks the replica. `ResolveClientOption` applies it too, for `rueidisotel.NewClient` and other constructors.

`DetectCurrentGCPZone` returns the zone of the caller, such as `us-central1-a`. It uses the `GCP_ZONE` or `CLOUD_ZONE` environment variable if set, and otherwise asks the Compute Engine metadata server with [`cloud.google.com/go/compute/metadata`](https://pkg.go.dev/cloud.google.com/go/compute/metadata). That library retries some transient failures, such as 5xx and 429 responses and, on Linux, refused or reset connections, at most 5 times with backoff. The lookup stops after 5 seconds, or when its context ends if sooner. A full resource path, such as `projects/123456789/zones/us-central1-a`, is reduced to the zone name. It returns an error if the zone can't be determined, such as outside Google Cloud without `GCP_ZONE`. `WithZoneAwareReads` then makes `NewClient` and `ResolveClientOption` return that error, rather than create a client that ignores zones.

Zone matching needs the servers to report their availability zone. Valkey reports it when its `availability-zone` config is set. Otherwise, reads are spread across all replicas.

### 2.2 Reader Endpoint (Cluster Mode Disabled)

With a reader endpoint in `Standalone.ReplicaAddress` (see [Cluster Mode Disabled with a Reader Endpoint](#cluster-mode-disabled-with-a-reader-endpoint)), the client sends:

| Commands | To |
|---|---|
| Read-only commands, such as `GET`, `MGET`, `HGETALL` and `EVAL_RO`, sent with `Do`, `DoStream`, or `DoMulti` with only reads | Reader endpoint |
| Writes, blocking commands, transactions, and `DoMulti` batches with a write | Primary endpoint |
| Commands sent with `DoCache`, `DoMultiCache`, `Dedicated` or `Dedicate` | Primary endpoint |

- **No replicas.** Memorystore keeps the reader endpoint of an instance without replicas, but refuses its connections with `ERR no replicas found`. If that happens when the client is created, `NewClient` connects to the primary endpoint, and tries the reader endpoint again after 10s, then at most 5 minutes apart, until it accepts connections: new commands then use it. Subscriptions, streams and dedicated clients started before stay on the primary endpoint. If all replicas go away while the client runs, reads return errors until a replica is back: Memorystore doesn't send reader endpoint connections to the primary. Other constructors, given the `ClientOption` from `ResolveClientOption`, don't fall back to the primary endpoint.
- **Failovers.** Memorystore closes the connections of both endpoints with `ERR role change occurred`. Commands in flight fail, and rueidis reconnects on the next command.
- **Spreading reads.** The reader endpoint balances connections, not commands, across the replicas. By default, a client opens up to 4 connections to it, fewer with less than 4 CPUs. Set `PipelineMultiplex` for more connections, and `ConnLifetime` so that connections, with their reads, also move to replicas added later.

### 2.3 Read Your Writes

With `WithReadYourWrites(window)`, after the client writes to a hash slot, reads of that slot go to the primary for `window`, or 500ms if `window <= 0`. Choose a window longer than the replication lag of your instance. It works with `WithZoneAwareReads` and with a reader endpoint:

```go
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
}, rueidisgcp.WithZoneAwareReads(), rueidisgcp.WithReadYourWrites(500*time.Millisecond))
```

Only writes sent with `Do` and `DoMulti` are tracked: writes sent with `Dedicated`, `Dedicate`, `DoStream` or `DoMultiStream`, and writes made by other clients, are not. `NewClient` applies it by wrapping the client, so `ResolveClientOption` ignores it.

---

## 3. In-Transit Encryption (TLS)

Instances with in-transit encryption turned on accept only TLS connections. rueidis supports TLS through `ClientOption.TLSConfig`: set it to a `tls.Config` that trusts the instance's server CA certificates. `NewClient` and `ResolveClientOption` keep the `TLSConfig` you set, so TLS works the same with IAM authentication, without it, and with `rueidis.NewClient`. TLS needs no extra role on the workload identity.

### 3.1 Get the Server CA Certificates

The instance's server CA mode decides where the certificates come from:

```bash
gcloud memorystore instances describe INSTANCE --location=REGION \
  --format="value(transitEncryptionMode,serverCaMode,serverCaPool)"
```

Save them with the command for that mode. Keep every certificate the command returns:

```bash
# GOOGLE_MANAGED_PER_INSTANCE_CA, or empty on older instances
gcloud memorystore instances get-certificate-authority INSTANCE --location=REGION --format=json \
  | jq -r '.. | strings | select(contains("BEGIN CERTIFICATE"))' > server-ca.pem

# GOOGLE_MANAGED_SHARED_CA
gcloud memorystore instances get-shared-regional-certificate-authority --location=REGION --format=json \
  | jq -r '.. | strings | select(contains("BEGIN CERTIFICATE"))' > server-ca.pem

# CUSTOMER_MANAGED_CAS_CA (SERVER_CA_POOL is the instance's serverCaPool)
gcloud privateca pools get-ca-certs SERVER_CA_POOL --output-file=server-ca.pem
```

The Memorystore commands need read access to the instance, for example `roles/memorystore.viewer`. The CA Service command needs `privateca.caPools.get` on the pool (`roles/privateca.poolReader`).

### 3.2 Connect with TLS

Build a `tls.Config` from the saved file:

```go
pem, err := os.ReadFile("/etc/memorystore/server-ca.pem")
if err != nil {
	return err
}
roots := x509.NewCertPool()
if !roots.AppendCertsFromPEM(pem) {
	return errors.New("server-ca.pem holds no certificate")
}
tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
```

Then set it as `ClientOption.TLSConfig`:

```go
// Cluster mode with IAM authentication:
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
	TLSConfig:   tlsConfig,
}, rueidisgcp.WithDefaultIAM())

// Cluster mode disabled with a reader endpoint, no authentication:
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
	InitAddress: []string{"10.0.0.2:6379"},                                         // primary endpoint
	Standalone:  rueidis.StandaloneOption{ReplicaAddress: []string{"10.0.0.3:6379"}}, // reader endpoint
	TLSConfig:   tlsConfig,
})
```

* **Every certificate in the file is trusted.** A file saved while the instance has more than one CA, for example during a server CA rotation, verifies nodes signed by any of them. `AppendCertsFromPEM` skips blocks it can't parse and only reports whether it added at least one certificate, so check that the file holds every certificate the command returned, for example with `grep -c 'BEGIN CERTIFICATE' server-ca.pem`.
* **The file is read once**, when you build the `tls.Config`. After replacing it, create a new client. Per-instance CAs are valid for ten years and the next one can be downloaded about five years before the current one expires, so save the file again from time to time.
* **Nodes are checked by IP address.** Leave `ServerName` empty: rueidis then checks each node's certificate against the IP address it dials, including the node addresses it finds in cluster mode. Set `ServerName` only to check against another name.
* **Keep verification on.** A certificate from another CA fails the handshake with `x509: certificate signed by unknown authority`. Don't set `InsecureSkipVerify`.

### 3.3 Live Check

`live_tls` (in `examples/`) builds its `TLSConfig` this way, connects to a real instance the way `NewClient` does, PINGs every node (each one a separate TLS handshake) and runs SET and GET. Run it from the `examples` directory, on a VM in the instance's VPC network:

```bash
go run ./live_tls -primary=10.0.0.2:6379 -reader=10.0.0.3:6379 -ca-file=server-ca.pem
go run ./live_tls -discovery=10.0.0.15:6379 -ca-file=server-ca.pem -iam
```

The last line is `RESULT {"ok":true,...}` when every node answered over TLS. `-reader` is optional with `-primary`. `-duration=70m` keeps SET/GET traffic going and logs `STATS` every minute. With `-iam`, every login is logged as an `AUTH` line with a short hash of the token, never the token itself, so a long run shows when the token is renewed. `-conn-lifetime=5m` closes and reopens every connection every five minutes, so new logins and TLS handshakes keep happening during the run.
