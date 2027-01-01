<?php

// php artisan vendor:publish --tag=botguard-config
return [
    // Gateway URL this server calls for /v1/verify (server to server).
    'endpoint' => env('BOTGUARD_ENDPOINT', 'http://127.0.0.1:8090'),

    // Gateway URL the browser loads the widget from and talks to. Usually the
    // same public HTTPS address; differs when the server reaches the gateway
    // over an internal network.
    'public_endpoint' => env('BOTGUARD_PUBLIC_ENDPOINT', env('BOTGUARD_ENDPOINT', 'http://127.0.0.1:8090')),

    // From `botguard-ctl app create` (public, safe in pages) and
    // `botguard-ctl secret create` (server only: never in views or JS).
    'app_key' => env('BOTGUARD_APP_KEY'),
    'secret_id' => env('BOTGUARD_SECRET_ID'),
    'secret_key' => env('BOTGUARD_SECRET_KEY'),

    // Seconds. Empty, zero, negative or non-numeric values fall back to the
    // defaults, values under 0.05 are raised to 0.05: a verify call is never
    // left without a time limit (cURL treats 0 as "wait forever").
    'timeout' => env('BOTGUARD_TIMEOUT', 3.0),
    'connect_timeout' => env('BOTGUARD_CONNECT_TIMEOUT', 1.0),

    // Extra attempts after a network error or 5xx, re-signed with the same request_id.
    'retries' => (int) env('BOTGUARD_RETRIES', 1),

    // Form field the widget fills with the token.
    'field' => 'botguard_token',

    // passes() and the botguard validation rules treat these passes as
    // failures unless allowed here: the accessible fallback and the
    // capacity-degraded path are proof of work only (cheap for bots), and a
    // high-risk client may be automation that solved the hardest picture.
    // botguard()->lastStepUp() tells why, so the page can offer an SMS code
    // instead. verify() always returns the gateway's result unchanged.
    // Page origins a pass must come from, comma separated in the env:
    // https://shop.example.com, or https://*.example.com for any subdomain.
    // Set it when the app's allowed origins in the gateway use a wildcard or
    // *, so a token earned on another site is refused. A pass from elsewhere,
    // or from a gateway too old to report the origin, fails passes() and the
    // validation rules. Empty checks nothing.
    'origins' => array_values(array_filter(array_map('trim', explode(',', (string) env('BOTGUARD_ORIGINS', ''))))),

    // Forward $request->ip() as client_ip on /v1/verify so the gateway can
    // flag tokens solved on one network prefix (IPv4 /24, IPv6 /48) and
    // submitted from another (VERIFY_IP_CHANGED in risk_reasons). Enable only
    // after configuring Laravel's TrustProxies middleware accurately.
    'send_client_ip' => env('BOTGUARD_SEND_CLIENT_IP', false),

    // When true, passes() and the validation rules treat a network-prefix or
    // exact-bucket change (IP_CHANGED, EXACT_IP_CHANGED, or VERIFY_IP_CHANGED)
    // as a failure. Off by default because mobile visitors may switch between
    // Wi-Fi and cellular.
    'reject_ip_change' => env('BOTGUARD_REJECT_IP_CHANGE', false),

    'accept' => [
        'fallback' => env('BOTGUARD_ACCEPT_FALLBACK', false),
        'degraded' => env('BOTGUARD_ACCEPT_DEGRADED', false),
        'high_risk' => env('BOTGUARD_ACCEPT_HIGH_RISK', false),
    ],
];
