<?php

declare(strict_types=1);

// "radar" always shows the 8-frame 15fps Random-Dot Kinematogram coherent-motion click puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('radar', fn(string $user) => "秒杀资格已锁定（演示），抢购人 {$user}");
