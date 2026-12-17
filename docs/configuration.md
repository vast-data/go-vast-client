This struct configures how the client connects to the VAST API.

Example with all fields:

```go
config := &client.VMSConfig{
    Host:           "10.27.40.1",
    Port:           443,
    Username:       "admin",
    Password:       "123456",
    ApiToken:       "",        // Alternative to Username/Password
    UseBasicAuth:   false,     // Use HTTP Basic Auth instead of JWT
    Tenant:         "mytenant", // Optional tenant for scoped authentication
    SslVerify:      nil,       // *bool: nil or true verifies certificates (default); false disables
    RespectProxy:   true,      // Respect proxy environment variables (HTTP_PROXY, HTTPS_PROXY, NO_PROXY)
    Timeout:        &timeout,
    MaxConnections: 10,
    UserAgent:      "vast-go-client/1.0",
    ApiVersion:     "v5",
    Context:        ctx,       // Optional external context for request control
    BeforeRequestFn: func(ctx context.Context, r *http.Request, verb, url string, body io.Reader) error {
        log.Printf("Request: %s %s", verb, url)
        return nil
    },
    AfterRequestFn: func(ctx context.Context, response client.Renderable, statusCode int) (client.Renderable, error) {
        // Runs for every attempt: 2xx, non-2xx (e.g. 503), and transport failures (statusCode 0).
        // On failure response is nil — do not call PrettyTable() without a nil check.
        // Empty Record{} still means a successful empty body.
        if response == nil {
            log.Printf("Response: status_code=%d unsuccessful", statusCode)
            return nil, nil
        }
        log.Printf("Response: status_code=%d\n%s", statusCode, response.PrettyTable())
        return response, nil
    },
}
```

| Field           | Type                                                                                 | Description                                                                                                                                                                                                                            | Required | Default          |
|-----------------|--------------------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|--------|------------------|
| `Host`          | `string`                                                                             | Hostname or IP of the VMS API server.                                                                                                                                                                                                  | ✅      | —                |
| `Port`          | `uint64`                                                                             | Port for the API server.                                                                                                                                                                                                               | ❌      | `443`            |
| `Username`      | `string`                                                                             | Username for authentication (used with `Password`).                                                                                                                                                                                    | ⚠️     | —                |
| `Password`      | `string`                                                                             | Password for authentication (used with `Username`).                                                                                                                                                                                    | ⚠️     | —                |
| `ApiToken`      | `string`                                                                             | Optional API token (alternative to username/password). Takes priority over other auth methods.                                                                                                                                         | ⚠️     | —                |
| `UseBasicAuth`  | `bool`                                                                               | Use HTTP Basic Authentication instead of JWT (requires `Username`/`Password`).                                                                                                                                                         | ❌      | `false`          |
| `Tenant`        | `string`                                                                             | Optional tenant name for tenant scoped authentication (tenant admin).                                                                                                                                                                  | ❌      | —                |
| `SslVerify`     | `*bool`                                                                              | Verify TLS certificates. `nil` or `true` verify; `false` disables SSL verification. See [TLS and Certificate Verification](#tls-and-certificate-verification).                                                                                                         | ❌ | `nil` (verify) |
| `TLS`           | `*TLSConfig`                                                                         | Custom CA for the VMS server certificate and/or client certificate for VMS mTLS. See [TLSConfig Options](#tlsconfig-options).                                                                                                                    | ❌ | `nil` |
| `TLSOpts`       | `[]func(*tls.Config)`                                                                | Hooks applied in order to the generated `*tls.Config` after `SslVerify` and `TLS`.                                                                                                                                                     | ❌      | —                |
| `RespectProxy`  | `bool`                                                                               | Respect proxy environment variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`).                                                                                                                                                         | ❌      | `false`          |
| `Timeout`       | `*time.Duration`                                                                     | HTTP timeout for API requests. If `nil`, a default is used.                                                                                                                                                                            | ❌      | `30s`            |
| `MaxConnections`| `int`                                                                                | Max concurrent HTTP connections.                                                                                                                                                                                                       | ❌      | `10`             |
| `UserAgent`     | `string`                                                                             | Optional custom `User-Agent` string for HTTP requests.                                                                                                                                                                                 | ❌      | `vast-go-client` |
| `ApiVersion`    | `string`                                                                             | Optional API version to use for requests.                                                                                                                                                                                              | ❌      | `v5`             |
| `Context`       | `context.Context`                                                                    | Optional external context for controlling HTTP request lifecycle. Used as parent context for all requests.                                                                                                                             | ❌ | `nil` |
| `BeforeRequestFn`    | `func(ctx context.Context, r *http.Request, verb, url string, body io.Reader) error` | Optional hook executed before each request. Useful for logging or mutation.                                                                                                                                                            | ❌      | —                |
| `AfterRequestFn`    | `func(ctx context.Context, response Renderable, statusCode int) (Renderable, error)` | Optional hook after every HTTP attempt (2xx, non-2xx, and transport failures with `statusCode` 0). `response` is `nil` on failure; empty `Record{}` is a successful empty body. Nil-check before calling methods like `PrettyTable()`. | ❌   | —                |

### TLSConfig Options

Fields of `VMSConfig.TLS` (`*client.TLSConfig`). Each item is given as a file path **or** as PEM data, not both.
See [TLS and Certificate Verification](#tls-and-certificate-verification) for examples.

| Field            | Type     | Description                                                                                                                                                 | Default |
|------------------|----------|-------------------------------------------------------------------------------------------------------------------------------------------------------------|---------|
| `CACertPath`     | `string` | Path to the CA bundle that signs the VMS server certificate. Replaces the system roots. Read once when the client is created. Ignored when `SslVerify` points to `false`. | —       |
| `CACertPEM`      | `[]byte` | Same as `CACertPath`, given as PEM data.                                                                                                                    | —       |
| `ClientCertPath` | `string` | Path to the client certificate for mTLS. Requires `ClientKeyPath`. Re-read on each new connection, so a rotated certificate is used without recreating the client. | —       |
| `ClientKeyPath`  | `string` | Path to the private key of `ClientCertPath`.                                                                                                                | —       |
| `ClientCertPEM`  | `[]byte` | Client certificate for mTLS as PEM data. Requires `ClientKeyPEM`.                                                                                           | —       |
| `ClientKeyPEM`   | `[]byte` | Private key of `ClientCertPEM` as PEM data.                                                                                                                 | —       |
| `ServerName`     | `string` | Name used for SNI and to verify the server certificate, when it differs from `Host` (e.g. `Host` is an IP not in the certificate).                          | `Host`  |

## Authentication Methods

The client supports three authentication methods with the following priority:

1. **API Token** (highest priority) - if `ApiToken` is provided
2. **HTTP Basic Authentication** - if `UseBasicAuth=true` AND `Username/Password` are provided
3. **JWT Authentication** (default) - if `Username/Password` are provided

### JWT Authentication (Default)
```go
config := &client.VMSConfig{
    Host:     "10.27.40.1",
    Username: "admin",
    Password: "secret",
    // UseBasicAuth: false (or omitted) - uses JWT by default
}
```

### HTTP Basic Authentication
```go
config := &client.VMSConfig{
    Host:         "10.27.40.1",
    Username:     "admin",
    Password:     "secret",
    UseBasicAuth: true,  // Enable Basic Auth
}
```

### API Token Authentication
```go
config := &client.VMSConfig{
    Host:     "10.27.40.1",
    ApiToken: "your-api-token-here",
    // ApiToken always takes precedence
}
```

## TLS and Certificate Verification

All connections to VMS use HTTPS, and server certificate verification is enabled by default.

### Connecting to VMS with a self-signed certificate

VMS installations may use a self-signed certificate. To connect securely, provide the CA certificate
used to sign the VMS server certificate. For a self-signed certificate, this is the certificate itself:

```go
config := &client.VMSConfig{
    Host:     "10.27.40.1",
    Username: "admin",
    Password: "secret",
    TLS: &client.TLSConfig{
        CACertPEM: caPEM,
    },
}
```

Alternatively, provide the CA certificate as a file:

```go
TLS: &client.TLSConfig{
    CACertPath: "/etc/vast/ca.crt",
},
```

The CA certificate allows the client to verify the identity of the VMS server without disabling TLS
verification. It replaces the system roots for this client.

The server certificate must also match the host you connect to. If `Host` is an IP address or name
that is not in the certificate, set `ServerName` to a name the certificate contains:

```go
TLS: &client.TLSConfig{
    CACertPEM:  caPEM,
    ServerName: "vms.example.com",
},
```

### Mutual TLS (mTLS)

If your VMS deployment requires client certificates,
configure the client certificate and its private key:

```go
config := &client.VMSConfig{
    Host:     "vms.example.com",
    ApiToken: token,
    TLS: &client.TLSConfig{
        CACertPath:     "/etc/vast/tls/ca.crt",
        ClientCertPath: "/etc/vast/tls/client.crt",
        ClientKeyPath:  "/etc/vast/tls/client.key",
    },
}
```

The client certificate must be signed directly by the certificate installed on VMS.

VMS still requires authentication credentials (API token or username/password) in addition to the
client certificate.

You can provide certificates and private keys either as file paths or as PEM-encoded data. Client
certificate files are re-read on each new connection, so a rotated certificate is used without
recreating the client. All fields are listed in [TLSConfig Options](#tlsconfig-options).

### Additional TLS configuration

For advanced use cases, you can customize the TLS configuration using `TLSOpts`. The functions run in
order, after `SslVerify` and `TLS` are applied.

For example, to require TLS 1.3:

```go
config.TLSOpts = []func(*tls.Config){
    func(c *tls.Config) {
        c.MinVersion = tls.VersionTLS13
    },
}
```

### Disabling certificate verification

Certificate verification is enabled by default.

To explicitly disable it:

```go
sslVerify := false

config := &client.VMSConfig{
    Host:      "10.27.40.1",
    SslVerify: &sslVerify,
}
```

## Context Usage

The `Context` field allows you to control the lifecycle of all HTTP requests:

### Request Timeout
```go
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()

config := &client.VMSConfig{
    Host:    "10.27.40.1",
    Context: ctx,  // All requests will respect this 30s timeout
}
```

### Request Cancellation
```go
ctx, cancel := context.WithCancel(context.Background())

config := &client.VMSConfig{
    Host:    "10.27.40.1",
    Context: ctx,
}

// Later: cancel all in-flight requests
cancel()
```

## Proxy Configuration

By default, the client does not use proxy servers. To enable proxy support through environment variables, set `RespectProxy` to `true`:

```go
config := &client.VMSConfig{
    Host:         "10.27.40.1",
    Username:     "admin",
    Password:     "secret",
    RespectProxy: true,  // Enable proxy environment variables
}
```

When `RespectProxy` is `true`, the client will respect these standard environment variables:

- `HTTP_PROXY` or `http_proxy` - Proxy URL for HTTP requests
- `HTTPS_PROXY` or `https_proxy` - Proxy URL for HTTPS requests
- `NO_PROXY` or `no_proxy` - Comma-separated list of hosts to bypass the proxy

### Example with Proxy

```bash
# Set proxy environment variables
export HTTPS_PROXY="http://proxy.example.com:8080"
export NO_PROXY="localhost,127.0.0.1"

# Run your Go application
go run main.go
```

```go
config := &client.VMSConfig{
    Host:         "vast-api.example.com",
    Username:     "admin",
    Password:     "secret",
    RespectProxy: true,  // Client will use proxy.example.com:8080
}
```

### Disable Proxy

To explicitly disable proxy support (default behavior):

```go
config := &client.VMSConfig{
    Host:         "10.27.40.1",
    Username:     "admin",
    Password:     "secret",
    RespectProxy: false,  // Ignore proxy environment variables (default)
}
```
