<?php

declare(strict_types=1);

// "ribbon" always shows the 3D interwoven ribbon + Gestalt occlusion trace_end puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('ribbon', fn(string $user) => "奖品已领取（演示），领取人 {$user}");
