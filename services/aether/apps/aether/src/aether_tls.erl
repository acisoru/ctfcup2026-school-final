-module(aether_tls).
-export([server_options/2]).

-spec server_options(string(), string()) -> list().
server_options(CertFile, KeyFile) ->
    [
        {certfile, CertFile},
        {keyfile, KeyFile},
        {versions, ['tlsv1.3', 'tlsv1.2']},
        {ciphers, tls_ciphers()},
        {honor_cipher_order, true},
        {reuse_sessions, true},
        {secure_renegotiate, true}
    ].

tls_ciphers() ->
    [
        "TLS_AES_256_GCM_SHA384",
        "TLS_AES_128_GCM_SHA256",
        "TLS_CHACHA20_POLY1305_SHA256",
        "ECDHE-ECDSA-AES256-GCM-SHA384",
        "ECDHE-RSA-AES256-GCM-SHA384",
        "ECDHE-ECDSA-AES128-GCM-SHA256",
        "ECDHE-RSA-AES128-GCM-SHA256"
    ].
