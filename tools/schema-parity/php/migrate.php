<?php

declare(strict_types=1);

// Runs the migrations of the laravel-pbac version installed beside this file.
// The settings come from the environment: DB_DRIVER, DB_HOST, DB_DATABASE, PBAC_KEYS, PBAC_ORGANISATIONS
// (laravel-pbac 0.7 only) and PBAC_ORGANISATION_MORPH, which names the model
// that former organisation roles belong to.

use Illuminate\Contracts\Console\Kernel;
use Illuminate\Database\Eloquent\Model;
use KirchDev\Pbac\PbacServiceProvider;
use Orchestra\Testbench\Foundation\Application;

require __DIR__.'/vendor/autoload.php';

final class Organisation extends Model
{
    public function getMorphClass(): string
    {
        return (string) getenv('PBAC_ORGANISATION_MORPH');
    }
}

$app = Application::create(options: ['extra' => ['providers' => [PbacServiceProvider::class]]]);

$driver = (string) getenv('DB_DRIVER');
$connection = match ($driver) {
    'sqlite' => ['driver' => 'sqlite', 'database' => getenv('DB_DATABASE'), 'prefix' => '', 'foreign_key_constraints' => true],
    'pgsql' => [
        'driver' => 'pgsql', 'host' => getenv('DB_HOST'), 'port' => 5432, 'database' => getenv('DB_DATABASE'),
        'username' => 'pbac', 'password' => 'pbac', 'charset' => 'utf8', 'prefix' => '', 'schema' => 'public',
    ],
    default => [
        'driver' => $driver, 'host' => getenv('DB_HOST'), 'port' => 3306, 'database' => getenv('DB_DATABASE'),
        'username' => 'pbac', 'password' => 'pbac', 'charset' => 'utf8mb4', 'prefix' => '', 'strict' => true,
        // Each engine's own default, which the Go connection uses as well.
        'collation' => $driver === 'mysql' ? 'utf8mb4_0900_ai_ci' : 'utf8mb4_uca1400_ai_ci',
    ],
};

$keys = getenv('PBAC_KEYS') ?: 'id';
config([
    'database.default' => 'parity',
    'database.connections.parity' => $connection,
    'pbac.keys.primary_key_type' => $keys,
    'pbac.keys.model_morph_key_type' => $keys,
    'pbac.keys.target_morph_key_type' => $keys,
    'pbac.keys.organisation_key_type' => $keys,
    'pbac.organisation.enabled' => getenv('PBAC_ORGANISATIONS') === '1',
]);

$package = __DIR__.'/vendor/kirchdev/laravel-pbac/database';
$migrations = sys_get_temp_dir().'/pbac-migrations-'.bin2hex(random_bytes(4));
mkdir($migrations);
foreach (glob($package.'/migrations/*.php') as $file) {
    copy($file, $migrations.'/'.basename($file));
}

// laravel-pbac publishes the conversion of organisation roles for the
// application to name its organisation model in; it runs before the migration
// that adds the contexts.
$conversion = $package.'/organisation-upgrade/0001_01_01_000011_convert_organisation_roles_to_contexts.php';
if (getenv('PBAC_ORGANISATION_MORPH') && is_file($conversion)) {
    $source = str_replace(
        'public ?string $legacyContextModel = null;',
        'public ?string $legacyContextModel = \Organisation::class;',
        (string) file_get_contents($conversion),
        $replaced,
    );
    if ($replaced !== 1) {
        fwrite(STDERR, "The conversion migration has no legacyContextModel to set.\n");
        exit(1);
    }
    file_put_contents($migrations.'/0001_01_01_000005_convert_organisation_roles_to_contexts.php', $source);
}

$status = $app->make(Kernel::class)->call('migrate', ['--path' => $migrations, '--realpath' => true, '--force' => true]);
fwrite(STDERR, $app->make(Kernel::class)->output());
exit($status);
