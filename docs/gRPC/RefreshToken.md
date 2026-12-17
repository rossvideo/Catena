::: {.image-wrapper style="background-color: black; padding: 5px;"}
![Catena Logo](images/Catena%20Logo_PMS2191%20&%20White.png){style="width: 100%;"}
:::

# RefreshToken
Refreshes a client's access token with the one in the RPC metadata.

### IN
``` proto
/* 
 * Request to refresh the access token with the one in the RPC metadata
 * and extend the expiry time of all active connections to the exp 
 * claim in the new token.
 */
message RefreshTokenPayload {
  string reason = 1; // e.g. avoid timeout, key rotation, etc.
}
```

### OUT
``` proto
/* 
 * Response to the RefreshToken request.
 * connected is true when the presented token's identity matches a live
 * connection, and false when it matches none, so no stream was extended.
 * Any streams the client still holds stay open until their current expiry
 * and then close. The client should open a new stream with the new token
 * before that. False is a successful response, not an error.
 * exp is the new token's raw exp claim, with no leeway. It is 0 when
 * connected is false, or when the connection has no expiry. connected
 * true with exp 0 means the connection never expires and the client
 * should stop refreshing.
 */
message ConnectionStatus {
  bool connected = 1; // True when this token's identity matches a live connection
  uint64 exp = 2;     // Raw exp claim of the new token; 0 when there is no expiry
}
```

<div style="text-align: center">

[Next Page: RevokeAccess](RevokeAccess.html)

</div>