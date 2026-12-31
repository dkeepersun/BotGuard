<?php

declare(strict_types=1);

namespace BotGuard\Laravel\Rules;

use BotGuard\Laravel\BotGuard;
use Illuminate\Container\Container;
use Illuminate\Contracts\Validation\ImplicitRule;

/**
 * 'botguard_token' => [new BotGuardToken('login')]
 *
 * Implicit: a missing, empty or null field fails instead of being skipped,
 * with or without `required`.
 *
 * Running this rule consumes the token, and Laravel keeps validating the
 * remaining attributes after one fails, wherever this rule is placed (`bail`
 * only stops the rules of a single attribute). Validate the other fields
 * first and this rule in a separate step, or use stopOnFirstFailure() with
 * this rule last, so a typo in another field does not burn the token.
 */
final class BotGuardToken implements ImplicitRule
{
    public function __construct(
        private readonly string $action,
        private \Closure|string|null $intent = null,
        private ?string $intentHash = null,
    ) {
        if ($action === '') {
            throw new \InvalidArgumentException('BotGuardToken 需要 action，例如 new BotGuardToken(\'login\')');
        }
    }

    /** Bind a raw UTF-8 business subject (or lazy closure returning it) to this token check. */
    public function withIntent(\Closure|string $intent): self
    {
        $this->intent = $intent;
        return $this;
    }

    /** Bind a pre-hashed 64-character lowercase hex SHA-256 business intent digest. */
    public function withIntentHash(string $intentHash): self
    {
        $this->intentHash = $intentHash;
        return $this;
    }

    private bool $stepUp = false;

    public function passes($attribute, $value): bool
    {
        $guard = Container::getInstance()->make(BotGuard::class);
        $resolvedIntent = $this->intent instanceof \Closure ? ($this->intent)() : $this->intent;
        if ($resolvedIntent !== null && !is_string($resolvedIntent)) {
            $this->stepUp = false;
            return false;
        }
        $ok = $guard->passes($value, $this->action, $resolvedIntent, $this->intentHash);
        $this->stepUp = !$ok && $guard->lastStepUp() !== null;
        return $ok;
    }

    public function message(): string
    {
        return $this->stepUp ? '需要进一步验证' : '人机验证未通过，请重新验证';
    }
}
