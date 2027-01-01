<?php

declare(strict_types=1);

// "slit" always shows the 12-frame 20fps full-canvas Venetian-blind slit-scan 1-Tap puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('slit', fn(string $user) => "透视核验已通过（演示），操作人 {$user}");
