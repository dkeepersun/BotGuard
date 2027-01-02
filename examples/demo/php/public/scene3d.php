<?php

declare(strict_types=1);

// "scene3d" always shows the pure-Go ray-cast 3D spatial reasoning puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('scene3d', fn(string $user) => "藏品鉴定已发起（演示），委托人 {$user}");
