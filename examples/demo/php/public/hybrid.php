<?php

declare(strict_types=1);

// "hybrid" always shows the spatial-frequency decoupled giant background silhouette 1-Tap puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('hybrid', fn(string $user) => "巨像核验已通过（演示），操作人 {$user}");
