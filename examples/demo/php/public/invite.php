<?php

declare(strict_types=1);

// "invite" always shows the 2x4 mirror-image grid puzzle (see seed.sh).
require __DIR__ . '/../src/bootstrap.php';

handle_form('invite', fn(string $user) => "邀请已发送（演示），发起人 {$user}");
