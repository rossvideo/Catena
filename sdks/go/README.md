# Catena Go SDK

Let's start with some assumptions:

- The SDK shall provide a connection manager which will communicate with client applications and the service's business logic
- The service's business logic has no need to directly communicate with clients, it always uses the connection manager as an intermediary
- The SDK shall provide for the construction of in-memory representations of Device Models based on YAML/JSON representations
- The business logic "co-owns" the in-memory device model together with the connection manager. Before accessing the device model, each co-owner must acquire a lock to the DM
- The business logic and connection manager alert each other of changes they have made to the device model via channels that are designed for the purpose
- Two connection managers will be provided:
  - gRPC with binary serialization
  - REST with JSON serialization

## In-memory Device Model

If we replicate the approach for the C++ SDK we create 3 related objects for each parameter & command in the device model:

- A value object
- A param descriptor object
- A param with value object - one for each top-level parameter

The value objects are as small as possible. For example a parameter of 32-bit integer type has its value represented by a 32-bit integer in memory.

The param descriptor provides the connection manager with intelligent access to the value object:

- applies authorization
- applies constraints

The connection manager only ever accesses a piece of the device model state via a param descriptor object

The business logic, however, can simply `my_int32_param = 3;` but it then has the responsiblity of sending a message to the connection manager that `my_int32_param` has changed value which will allow the connection manager to relay the news to all connected clients.


`STRUCT` objects map directly to `struct` instances in-memory.

So the following param descriptor in a device model...

```json
{
    "location": {
        "type": "STRUCT",
        "params": {
            "longitude": {
                "type": "FLOAT32"
                "value": { "float32_value": 0.0 }
            },
            "latitude": {
                "type": "FLOAT32",
                "value": { "float32_value": 0.0 }
            }
        },
        "value": {
          "struct_value": {
            "longitude": 41.0,
            "latitude": 10.0
          }
        }
    }
}
```

Would define a user-defined type:

```go
type Location struct {
    longitude float32,
    latitude float32
}
```

And create an object in memory

```go
location := Location{longitude: 41.0, latitude 10.0}
```

Similarly `ARRAY` parameter types map to arrays in memory.

We need to discuss what `STRUCT_VARIANT` maps to, perhaps something close to this...

```go
type ValueType int

const (
    IntType ValueType = iota
    StringType
)

type Variant struct {
    Type  ValueType
    IntVal int
    StrVal string
}

func (v Variant) Print() {
    switch v.Type {
    case IntType:
        fmt.Println("int:", v.IntVal)
    case StringType:
        fmt.Println("string:", v.StrVal)
    }
}
```

## SDK Configuration

The SDK uses a unified configuration system. All settings are loaded from environment variables with a configurable prefix.

### Usage

```go
import "github.com/rossvideo/catena/sdks/go/pkg/catena"

func main() {
    // Initialize SDK (parses env vars, supports -v flags)
    cfg, err := catena.InitOptions(catena.Options{AppName: "my_service"})
    if err != nil {
        log.Fatal(err)
    }
    defer catena.Close()

    // Use cfg.Port for server, catena.IsDev() for environment checks, etc.
}
```

### Environment Variables

All variables use the same prefix (default: `CATENA`). Replace `{PREFIX}` with your chosen prefix.

| Variable | Description | Allowed values | Default |
|---|---|---|---|
| `{PREFIX}_ENV` | Environment mode | `dev`, `prod` | `prod` |
| `{PREFIX}_PORT` | HTTP server port | Integer | `6254` |
| `{PREFIX}_LOG_DIR` | Directory for log files | Path | `./logs` |
| `{PREFIX}_SILENT` | Suppress all output | `true` | — |
| `{PREFIX}_LOG_LEVEL` | Logging verbosity | `debug`, `info`, `warn`, `error` | `error` |
| `{PREFIX}_LOG_FILE` | Enable file logging | `true`, `false` | `true` |
| `{PREFIX}_LOG_CONSOLE` | Enable console logging | `true`, `false` | `true` |
| `{PREFIX}_LOG_JSON` | Output logs as JSON | `true` | — |

### Custom Prefix

```go
// Use the default CATENA prefix (no arguments needed)
cfg, err := catena.InitOptions()  // reads CATENA_ENV, CATENA_PORT, etc.

// Use a custom prefix for your application
cfg, err := catena.InitOptions(catena.Options{Prefix: "MYAPP", AppName: "my_app"})  // reads MYAPP_ENV, MYAPP_PORT, etc.
```

### JWT

When authorization is enabled, an access token is rejected unless it carries `iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `jti`, and `scope`, and at least one of `azp` and `client_id`. `sid` may be omitted. `scope` must be a string and may be empty. `aud` may be a string or an array of strings. `jti` is not checked as a UUID. These presence and type checks always run. There is no option to turn one of them off.

`exp` must not have passed, `nbf` must have been reached, and `iat` must not be in the future. `JwtValidationOptions.Leeway` applies to all three.

## Container Healthchecks

[`cmd/catena-healthcheck`](cmd/catena-healthcheck) is a static binary for container `HEALTHCHECK`s and Kubernetes exec probes, usable in distroless images. It reads the same environment variables and flags as the device and checks every enabled transport (REST and/or gRPC).

```sh
go get -tool github.com/rossvideo/catena/sdks/go/cmd/catena-healthcheck
go tool catena-healthcheck --use-rest
```

See the [package documentation](cmd/catena-healthcheck/doc.go) (or `go doc github.com/rossvideo/catena/sdks/go/cmd/catena-healthcheck`) for options, TLS behavior, exit codes and a Dockerfile example.
