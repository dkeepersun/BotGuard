<?php

declare(strict_types=1);

// "gabor" always shows the V1 co-circular Gabor contour 1-Tap puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('gabor', fn(string $user) => "圆环核验已通过（演示），操作人 {$user}");
