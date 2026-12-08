param(
    [Parameter(Position = 0)]
    [ValidateSet("tidy", "test", "vet", "build", "run", "check", "docker-up", "docker-down", "docker-db", "help")]
    [string]$Task = "help",

    [switch]$Docker
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$GoImage = "golang:1.26-alpine"

function Has-LocalGo {
    return $null -ne (Get-Command "go" -ErrorAction SilentlyContinue)
}

function Invoke-Go {
    param([string[]]$GoArgs)

    if (-not $Docker -and (Has-LocalGo)) {
        Write-Host "[local go] go $($GoArgs -join ' ')" -ForegroundColor Cyan
        & go @GoArgs
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
        return
    }

    Write-Host "[docker go] go $($GoArgs -join ' ')" -ForegroundColor Yellow
    $dockerArgs = @("run", "--rm", "-v", "${RepoRoot}:/src", "-w", "/src")
    $envFile = Join-Path $RepoRoot ".env"
    if (Test-Path $envFile) {
        $dockerArgs += @("--env-file", $envFile)
    }
    $dockerArgs += @($GoImage, "go") + $GoArgs
    & docker @dockerArgs
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

switch ($Task) {
    "tidy" {
        Invoke-Go @("mod", "tidy")
    }
    "test" {
        Invoke-Go @("test", "-v", "./...")
    }
    "vet" {
        Invoke-Go @("vet", "./...")
    }
    "build" {
        if (-not $Docker -and (Has-LocalGo)) {
            Invoke-Go @("build", "-o", "crossdb.exe", "./cmd/crossdb")
        } else {
            Invoke-Go @("build", "-o", "crossdb", "./cmd/crossdb")
        }
    }
    "check" {
        Invoke-Go @("run", "./cmd/crossdb", "-config", "config/databases.yaml", "-check")
    }
    "run" {
        Invoke-Go @("run", "./cmd/crossdb", "-config", "config/databases.yaml")
    }
    "docker-up" {
        docker compose up --build
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }
    "docker-down" {
        docker compose down -v
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }
    "docker-db" {
        docker compose up -d postgres
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }
    default {
        Write-Host @"
PG CrossDB Dev Runner (works with or without local Go)

Usage:
  .\scripts\dev.ps1 <task> [-Docker]

Tasks:
  tidy         Run 'go mod tidy' (uses local Go, falls back to Docker)
  test         Run 'go test -v ./...' (uses local Go, falls back to Docker)
  vet          Run 'go vet ./...' (uses local Go, falls back to Docker)
  build        Build the crossdb binary
  check        Validate config and database connectivity (local mode)
  run          Run PG CrossDB locally (without Docker)
  docker-up    Build and run PostgreSQL + PG CrossDB in Docker Compose
  docker-down  Stop and remove Docker Compose containers & volumes
  docker-db    Start only PostgreSQL (port 5433) in Docker for local Go dev

Flags:
  -Docker      Force using the golang Docker image even if local Go is installed
"@
    }
}
