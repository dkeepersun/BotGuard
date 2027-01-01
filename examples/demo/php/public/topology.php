<?php

declare(strict_types=1);

// "topology" always shows the 2x4 Kanizsa Gestalt & 3D Hopf-link topology grid puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('topology', fn(string $user) => "提现申请已提交（演示），申请人 {$user}");
