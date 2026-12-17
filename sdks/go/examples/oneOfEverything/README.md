# One of Everything

Reference server for the Catena Go SDK. The same handlers serve REST and gRPC.

Authorization is **off by default** so the web UI runs without an identity provider. Pass `--authz` when you want the server to require a bearer token.

## Run the demo

From the oneOfEverthing directory run:

```bash
go run . --use-rest --authz=false
```

Open http://localhost:9080/. No token is required.

Add `--use-grpc` to also listen for gRPC. At least one transport must be enabled.

## Authorize in the web UI

The **Authorize** button offers three ways to send a bearer token. A leading `Bearer ` is stripped. The token is kept for this browser tab and sent on every Catena request, including the live update stream.

1. Paste an access token and choose **Apply**.
2. **Generate Unsigned Token** builds an unsigned JWT from the **Scopes** and **Claims** menus. Use this when signature validation is off. A blank claim is left out of the token. A blank `jti` still gets a new id on each token. `exp`, `nbf`, and `iat` are seconds from the moment the token is generated. The defaults are the claims the server requires: `iss`, `sub`, `aud`, `exp`, `nbf`, `iat`, `jti`, `scope`, and `azp`. `client_id` and `sid` start blank.
3. **Sign in with Keycloak** opens the keycloak realm's login page and applies the signed access token for the account you use. The Scopes and Claims menus do not apply to this token.

## Authorization without Keycloak

Signature validation stays on unless you pass `--jwt-insecure-skip-signature-validation`. That flag turns off the signature check only. The server still requires every claim listed above, compares `iss` and `aud` with the configured values, and still rejects a token whose `exp`, `nbf`, or `iat` is outside the allowed window.

Authorization needs an issuer and an audience even when the signature check is off, and the server will not start without them. To run the example without Keycloak, pass both along with that flag. The page fills `iss` and `aud` in the Claims menu from these values:

```bash
go run . --use-rest --jwt-insecure-skip-signature-validation --jwt-issuer=catena-demo --jwt-audience=catena-demo
```

In the page, open **Authorize**, set the scopes and claims you want, and choose **Generate unsigned**. An empty claim is left out of the token. The token is applied for this browser tab.

`--jwt-audience` takes a comma-separated list. A token passes when its `aud` contains all of them, or any one of them with `--jwt-audience-match=any`. In the Claims menu, list several audiences in the `aud` field separated by commas to send an array.

## Sign in with Keycloak

Use a Keycloak realm that is already running. Pass its issuer URL, the realm URL Keycloak publishes (for example `--jwt-issuer=https://keycloak.example.com/realms/catena`). That URL is the `iss` claim the server expects, and the address the browser opens for login.

The realm needs a public client named `oneofeverything` and a redirect URI of `http://localhost:9080/*`. Tokens should be signed with ES256, which is what the SDK accepts by default. The server loads the signing keys from the issuer's OpenID Connect discovery document (`/.well-known/openid-configuration`).

A default Keycloak access token includes `jti`, `azp`, and `sid`. It does not include `client_id`; `azp` is enough. It also does not include `nbf`, which the server requires. Add a client protocol mapper so the access token carries one:

- Mapper type: Hardcoded claim
- Token Claim Name: `nbf`
- Claim value: `1` (any past Unix timestamp works, including `0`, the Unix epoch)
- Claim JSON Type: long
- Add to access token: on

The server also requires `--jwt-audience`, and the token's `aud` must contain it. Keycloak's default `aud` is `account`.

Start the example:

```bash
go run . --use-rest --jwt-issuer=https://keycloak.example.com/realms/catena --jwt-audience=account
```

Open http://localhost:9080/. Requests fail until you have a valid token.

Choose **Authorize**, then **Sign in with Keycloak**. The browser goes to Keycloak's login page. After you sign in, Keycloak sends the browser back to the demo, and the page exchanges the login code for a signed access token. That token is stored for this browser tab and sent on later requests. Its scopes are based on the account you used to sign in within the keycloak.
