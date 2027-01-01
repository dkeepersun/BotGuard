<?php

declare(strict_types=1);

namespace BotGuard;

/**
 * Passed or Rejected. Caller errors and unknown outcomes are exceptions, so a
 * misconfiguration can never be mistaken for "the user failed the check".
 */
final class VerifyResult
{
    /** Reason for a missing or malformed token; the SDK also returns it locally without calling the gateway. */
    public const TOKEN_INVALID = Reason::TOKEN_INVALID;
    public const TOKEN_EXPIRED = Reason::TOKEN_EXPIRED;
    public const TOKEN_CONSUMED = Reason::TOKEN_CONSUMED;
    public const APP_MISMATCH = Reason::APP_MISMATCH;
    public const ACTION_MISMATCH = Reason::ACTION_MISMATCH;
    public const ORIGIN_NOT_ALLOWED = Reason::ORIGIN_NOT_ALLOWED;
    public const INTENT_MISMATCH = Reason::INTENT_MISMATCH;

    /** Step-up reasons, see stepUp(). */
    public const STEP_UP_FALLBACK = Reason::STEP_UP_FALLBACK;
    public const STEP_UP_DEGRADED = Reason::STEP_UP_DEGRADED;
    public const STEP_UP_HIGH_RISK = Reason::STEP_UP_HIGH_RISK;

    /** Network-change risk reasons, see ipChanged(). */
    public const IP_CHANGED = Reason::IP_CHANGED;
    public const EXACT_IP_CHANGED = Reason::EXACT_IP_CHANGED;
    public const VERIFY_IP_CHANGED = Reason::VERIFY_IP_CHANGED;

    private function __construct(
        private readonly bool $ok,
        /** Contract reason code when rejected, e.g. TOKEN_EXPIRED. Unknown codes are still rejections. */
        public readonly ?string $reason,
        public readonly ?string $appKey,
        public readonly ?string $action,
        public readonly ?int $verifiedAt,
        public readonly string $requestId,
        /** How the token was earned: invisible, slider or fallback (null for older gateways). */
        public readonly ?string $challengeKind = null,
        /** low / medium / high, as scored by the gateway. */
        public readonly ?string $riskLevel = null,
        /** @var list<string> reason codes such as NO_SIGNALS, FALLBACK_CHOSEN or CAPACITY_DEGRADED */
        public readonly array $riskReasons = [],
        /** Page origin the token was earned on, e.g. https://shop.example.com (null for older gateways). Check it when the app allows wildcard or any origin. */
        public readonly ?string $origin = null,
    ) {
    }

    /** @param list<string> $riskReasons */
    public static function ofPass(string $appKey, string $action, int $verifiedAt, string $requestId,
        ?string $challengeKind = null, ?string $riskLevel = null, array $riskReasons = [], ?string $origin = null): self
    {
        return new self(true, null, $appKey, $action, $verifiedAt, $requestId, $challengeKind, $riskLevel, $riskReasons, $origin);
    }

    public static function ofReject(string $reason, string $requestId): self
    {
        return new self(false, $reason, null, null, null, $requestId);
    }

    /** Only a pass may let the business operation run. */
    public function passed(): bool
    {
        return $this->ok;
    }

    /** The token was refused (see $reason); ask the user to verify again. */
    public function rejected(): bool
    {
        return !$this->ok;
    }

    /**
     * Why a passed token still needs a second check such as an SMS code, or
     * null: it was cheap for a bot to earn (the accessible fallback, then the
     * capacity-degraded path) or the risk is high. passed() stays true; the
     * caller has to act on this.
     */
    public function stepUp(): ?string
    {
        return match (true) {
            !$this->ok => null,
            $this->challengeKind === 'fallback' => self::STEP_UP_FALLBACK,
            in_array('CAPACITY_DEGRADED', $this->riskReasons, true) => self::STEP_UP_DEGRADED,
            $this->riskLevel === 'high' => self::STEP_UP_HIGH_RISK,
            default => null,
        };
    }

    /**
     * Whether a passed token switched network prefixes (IPv4 /24, IPv6 /48) or
     * exact IP buckets (IPv4 /32, IPv6 /64) between issue, solve, and verify
     * (IP_CHANGED, EXACT_IP_CHANGED, or VERIFY_IP_CHANGED). Off in stepUp()
     * because mobile visitors legitimately switch between Wi-Fi and cellular.
     */
    public function ipChanged(): bool
    {
        return $this->ok && (
            in_array(self::VERIFY_IP_CHANGED, $this->riskReasons, true)
            || in_array(self::IP_CHANGED, $this->riskReasons, true)
            || in_array(self::EXACT_IP_CHANGED, $this->riskReasons, true)
        );
    }

    /** @return array<string, mixed> */
    public function toArray(): array
    {
        return [
            'passed' => $this->ok,
            'reason' => $this->reason,
            'app_key' => $this->appKey,
            'action' => $this->action,
            'verified_at' => $this->verifiedAt,
            'request_id' => $this->requestId,
            'challenge_kind' => $this->challengeKind,
            'risk_level' => $this->riskLevel,
            'risk_reasons' => $this->riskReasons,
            'origin' => $this->origin,
        ];
    }
}
