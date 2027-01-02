<?php

declare(strict_types=1);

// "shadow" always shows the 3D cast-shadow anomaly 1-Tap puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('shadow', fn(string $user) => "光影核验已通过（演示），操作人 {$user}");
