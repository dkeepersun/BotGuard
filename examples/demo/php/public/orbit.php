<?php

declare(strict_types=1);

// "orbit" always shows the curved-orbit + coupled-rotation slider puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('orbit', fn(string $user) => "设备已解锁（演示），操作人 {$user}");
