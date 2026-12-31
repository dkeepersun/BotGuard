<?php

declare(strict_types=1);

// "redeem" always shows the 3x3 grid-count puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('redeem', fn(string $user) => "兑换成功（演示），用户 {$user}");
