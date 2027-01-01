<?php

declare(strict_types=1);

namespace BotGuard;

/**
 * Contract rejection, step-up, and risk reason constants (api/contract-v1.md).
 */
final class Reason
{
    public const TOKEN_INVALID = 'TOKEN_INVALID';
    public const TOKEN_EXPIRED = 'TOKEN_EXPIRED';
    public const TOKEN_CONSUMED = 'TOKEN_CONSUMED';
    public const APP_MISMATCH = 'APP_MISMATCH';
    public const ACTION_MISMATCH = 'ACTION_MISMATCH';
    public const ORIGIN_NOT_ALLOWED = 'ORIGIN_NOT_ALLOWED';
    public const INTENT_MISMATCH = 'INTENT_MISMATCH';

    public const STEP_UP_FALLBACK = 'STEP_UP_FALLBACK';
    public const STEP_UP_DEGRADED = 'STEP_UP_DEGRADED';
    public const STEP_UP_HIGH_RISK = 'STEP_UP_HIGH_RISK';

    public const IP_CHANGED = 'IP_CHANGED';
    public const EXACT_IP_CHANGED = 'EXACT_IP_CHANGED';
    public const VERIFY_IP_CHANGED = 'VERIFY_IP_CHANGED';

    private function __construct()
    {
    }
}
