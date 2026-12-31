<?php

declare(strict_types=1);

// "booking" always shows the analog-clock reading puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('booking', fn(string $user) => "预约成功（演示），用户 {$user}");
