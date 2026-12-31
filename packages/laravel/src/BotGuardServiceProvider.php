<?php

declare(strict_types=1);

namespace BotGuard\Laravel;

use BotGuard\Client;
use BotGuard\Exception\CallerErrorException;
use BotGuard\Laravel\View\Widget;
use Illuminate\Container\Container;
use Illuminate\Support\ServiceProvider;
use Psr\Log\LoggerInterface;
use Psr\Log\NullLogger;

final class BotGuardServiceProvider extends ServiceProvider
{
    /** Same floor as the SDK: a timeout is never zero, i.e. never unlimited. */
    private const MIN_TIMEOUT = 0.05;

    public function register(): void
    {
        $this->mergeConfigFrom(__DIR__ . '/../config/botguard.php', 'botguard');

        // Resolved lazily, on the first verify: a missing configuration must
        // not break booting, artisan or page rendering, only verification.
        $this->app->singleton(Client::class, function ($app) {
            $c = (array) $app['config']['botguard'];
            if (empty($c['secret_id']) || empty($c['secret_key']) || empty($c['app_key'])) {
                throw new CallerErrorException(
                    'BotGuard 未配置：请设置 BOTGUARD_APP_KEY、BOTGUARD_SECRET_ID、BOTGUARD_SECRET_KEY', 0, 'NOT_CONFIGURED');
            }
            return new Client((string) ($c['endpoint'] ?? ''), (string) $c['secret_id'], (string) $c['secret_key'], [
                'app_key' => (string) $c['app_key'],
                'timeout' => self::seconds($c['timeout'] ?? null, 3.0),
                'connect_timeout' => self::seconds($c['connect_timeout'] ?? null, 1.0),
                'retries' => max(0, (int) ($c['retries'] ?? 0)),
            ]);
        });
        $this->app->scoped(BotGuard::class, function ($app) {
            $sendIp = filter_var($app['config']['botguard.send_client_ip'] ?? false, FILTER_VALIDATE_BOOLEAN);
            $rejectIp = filter_var($app['config']['botguard.reject_ip_change'] ?? false, FILTER_VALIDATE_BOOLEAN);
            $ipResolver = $sendIp ? static function () use ($app): ?string {
                if (!$app->bound('request')) {
                    return null;
                }
                $req = $app->make('request');
                if (!is_object($req) || !method_exists($req, 'ip')) {
                    return null;
                }
                $ip = $req->ip();
                return is_string($ip) ? $ip : null;
            } : null;

            return new BotGuard(
                static fn (): Client => $app->make(Client::class),
                self::logger($app),
                self::accept($app['config']['botguard.accept'] ?? []),
                array_values(array_filter((array) ($app['config']['botguard.origins'] ?? []), 'is_string')),
                $ipResolver,
                $rejectIp,
            );
        });
    }

    public function boot(): void
    {
        $configPath = self::configPath($this->app, 'botguard.php');
        if ($configPath !== null) {
            $this->publishes([__DIR__ . '/../config/botguard.php' => $configPath], 'botguard-config');
        }

        $this->callAfterResolving('blade.compiler', static function ($blade): void {
            $blade->component('botguard', Widget::class);
        });

        // 'botguard_token' => 'botguard:login' or 'botguard:login,username'.
        // Implicit, so it also runs, and fails, when the field is missing,
        // empty or null: forgetting `required` must not skip the check.
        $this->callAfterResolving('validator', static function ($validator): void {
            $validator->extendImplicit('botguard', static function ($attribute, $value, $parameters, $validatorInstance = null): bool {
                // 'botguard:' parses as [null]; 'botguard:login,username' optionally binds a request field as intent.
                if (!is_array($parameters) || count($parameters) < 1 || count($parameters) > 2
                    || !is_string($parameters[0]) || trim($parameters[0]) === '') {
                    throw new \InvalidArgumentException('botguard 规则需要 action 参数（可选第二个意图字段名），例如 botguard:login 或 botguard:login,username');
                }
                $intent = null;
                if (count($parameters) === 2) {
                    if (!is_string($parameters[1]) || trim($parameters[1]) === '') {
                        throw new \InvalidArgumentException('botguard 规则的意图字段名不能为空，例如 botguard:login,username');
                    }
                    $field = trim($parameters[1]);
                    $data = is_object($validatorInstance) && method_exists($validatorInstance, 'getData')
                        ? $validatorInstance->getData()
                        : [];
                    $raw = is_array($data) ? self::arrayGet($data, $field) : null;
                    if (is_string($raw)) {
                        $intent = $raw;
                    } elseif (is_int($raw) || is_float($raw)) {
                        $intent = (string) $raw;
                    } else {
                        return false;
                    }
                    if ($intent === '') {
                        return false;
                    }
                }
                // The current container, not the one captured at boot (Octane).
                return Container::getInstance()->make(BotGuard::class)->passes($value, (string) $parameters[0], $intent);
            }, '人机验证未通过，请重新验证');
        });
    }

    /** @param array<string, mixed> $data */
    private static function arrayGet(array $data, string $key): mixed
    {
        if (array_key_exists($key, $data)) {
            return $data[$key];
        }
        foreach (explode('.', $key) as $segment) {
            if (!is_array($data) || !array_key_exists($segment, $data)) {
                return null;
            }
            $data = $data[$segment];
        }
        return $data;
    }

    /**
     * Step-up classes to let through, from config/env: only an explicit
     * true ("true", "1", "on", "yes") counts.
     *
     * @return array{fallback: bool, degraded: bool, high_risk: bool}
     */
    private static function accept(mixed $value): array
    {
        $value = is_array($value) ? $value : [];
        $on = static fn (string $k): bool => filter_var($value[$k] ?? false, FILTER_VALIDATE_BOOLEAN);
        return ['fallback' => $on('fallback'), 'degraded' => $on('degraded'), 'high_risk' => $on('high_risk')];
    }

    /** Seconds from config/env: empty, non-numeric or non-positive values use the default. */
    private static function seconds(mixed $value, float $default): float
    {
        if (is_string($value)) {
            $value = trim($value);
        }
        if (!is_int($value) && !is_float($value) && !(is_string($value) && is_numeric($value))) {
            return $default;
        }
        $s = (float) $value;
        return is_finite($s) && $s > 0 ? max($s, self::MIN_TIMEOUT) : $default;
    }

    private static function logger($app): LoggerInterface
    {
        foreach (['log', LoggerInterface::class] as $id) {
            if ($app->bound($id)) {
                $logger = $app->make($id);
                if ($logger instanceof LoggerInterface) {
                    return $logger;
                }
            }
        }
        return new NullLogger();
    }

    /** config_path() without depending on the Foundation helpers. */
    private static function configPath($app, string $file): ?string
    {
        if (method_exists($app, 'configPath')) {
            return $app->configPath($file);
        }
        if (function_exists('config_path')) {
            return config_path($file);
        }
        return null;
    }
}
