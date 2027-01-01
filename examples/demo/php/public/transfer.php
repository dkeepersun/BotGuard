<?php

declare(strict_types=1);

// "transfer" enables L4 Fortress 2-round heterogeneous step-up + exact IP locking + SQL anti-double-spend (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('transfer', fn(string $user) => "大额转账已放行（L4 堡垒双轮异构验证通过，演示），发起人 {$user}");
