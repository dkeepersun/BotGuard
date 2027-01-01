package io.botguard.sdk;

import java.io.IOException;

/**
 * Pluggable HTTP transport for {@link BotGuardClient}, enabling deterministic offline testing as
 * well as custom HTTP clients.
 */
@FunctionalInterface
public interface Transport {

    /**
     * Executes an HTTP request and returns the raw response.
     */
    TransportResponse send(TransportRequest request) throws IOException, InterruptedException;
}
