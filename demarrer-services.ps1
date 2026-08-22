# Demarre les dix services du backend MyMOFI.
#
# Chaque service est lance detache, avec sa sortie redirigee vers
# backend/journaux/<service>.log. La redirection n'est pas cosmetique : sans
# elle, les processus fils meurent avec la console qui les a lances, et le
# reseau se vide sans que rien ne l'explique.
#
# Le script est rejouable : un service deja en ecoute sur son port est laisse
# tel quel, il n'est jamais demarre deux fois.
#
#   .\demarrer-services.ps1              # demarre ce qui manque
#   .\demarrer-services.ps1 -Redemarrer  # arrete puis relance tout
#   .\demarrer-services.ps1 -Compiler    # recompile les binaires Go d'abord

param(
    [switch]$Redemarrer,
    [switch]$Compiler
)

$ErrorActionPreference = 'Stop'
$racine = $PSScriptRoot
$journaux = Join-Path $racine 'journaux'
New-Item -ItemType Directory -Force -Path $journaux | Out-Null

# ── Variables d'environnement partagees ─────────────────────────────────────
# Les services les lisent au demarrage ; les poser ici evite d'avoir un .env
# par service, qui divergerait au premier changement de mot de passe.
$envLocal = Join-Path $racine '.env.local'
if (Test-Path $envLocal) {
    Get-Content $envLocal | ForEach-Object {
        if ($_ -match '^\s*([A-Z_][A-Z0-9_]*)=(.*)$') {
            [Environment]::SetEnvironmentVariable($matches[1], $matches[2].Trim(), 'Process')
        }
    }
} else {
    Write-Warning ".env.local absent : les services demarreront avec leurs valeurs par defaut."
}

# ── Inventaire ──────────────────────────────────────────────────────────────
$services = @(
    @{ nom = 'auth';         port = 8081; dossier = 'go\services\auth';         exe = 'auth.exe';         go = $true }
    @{ nom = 'comptes';      port = 8082; dossier = 'go\services\comptes';      exe = 'comptes.exe';      go = $true }
    @{ nom = 'transactions'; port = 8083; dossier = 'go\services\transactions'; exe = 'transactions.exe'; go = $true }
    @{ nom = 'credits';      port = 8084; dossier = 'go\services\credits';      exe = 'credits.exe';      go = $true }
    @{ nom = 'sync';         port = 8085; dossier = 'go\services\sync';         exe = 'sync.exe';         go = $true }
    @{ nom = 'cotisations';  port = 8086; dossier = 'node\services\cotisations'; node = $true }
    @{ nom = 'assurances';   port = 8087; dossier = 'node\services\assurances';  node = $true }
    @{ nom = 'config';       port = 8088; dossier = 'node\services\config';      node = $true }
    @{ nom = 'ia';           port = 8089; dossier = 'python\services\ia';        python = $true }
    # La passerelle vient en dernier : elle sonde ses amonts au demarrage.
    @{ nom = 'gateway';      port = 8090; dossier = 'node\services\gateway';     node = $true }
)

function Get-PidSurPort($port) {
    $lignes = @(netstat -ano | Select-String "TCP.*:$port\s.*LISTENING")
    if ($lignes.Count -eq 0) { return $null }
    return ($lignes[0].ToString().Trim() -split '\s+')[-1]
}

function Stop-SurPort($port) {
    $procId = Get-PidSurPort $port
    if ($procId) {
        try { Stop-Process -Id $procId -Force -ErrorAction Stop } catch {}
        Start-Sleep -Milliseconds 400
    }
}

# ── Compilation Go, si demandee ─────────────────────────────────────────────
if ($Compiler) {
    foreach ($s in $services | Where-Object { $_.go }) {
        $chemin = Join-Path $racine $s.dossier
        Write-Host "compilation $($s.nom)..." -NoNewline
        # Le binaire doit etre libere avant d'etre reecrit : Windows verrouille
        # un executable en cours d'execution.
        Stop-SurPort $s.port
        Push-Location $chemin
        & go build -o $s.exe . 2>&1 | Out-Null
        $ok = $LASTEXITCODE -eq 0
        Pop-Location
        if ($ok) { Write-Host " ok" -ForegroundColor Green }
        else     { Write-Host " ECHEC" -ForegroundColor Red }
    }
}

# ── Demarrage ───────────────────────────────────────────────────────────────
foreach ($s in $services) {
    if ($Redemarrer) { Stop-SurPort $s.port }

    if (Get-PidSurPort $s.port) {
        Write-Host ("{0,-13} {1}  deja en ecoute" -f $s.nom, $s.port) -ForegroundColor DarkGray
        continue
    }

    $chemin = Join-Path $racine $s.dossier
    if (-not (Test-Path $chemin)) {
        Write-Host ("{0,-13} {1}  dossier introuvable" -f $s.nom, $s.port) -ForegroundColor Red
        continue
    }

    $sortie = Join-Path $journaux "$($s.nom).log"
    $erreur = Join-Path $journaux "$($s.nom).err.log"

    if ($s.go) {
        $binaire = Join-Path $chemin $s.exe
        if (-not (Test-Path $binaire)) {
            Write-Host ("{0,-13} {1}  binaire absent — relancez avec -Compiler" -f $s.nom, $s.port) -ForegroundColor Red
            continue
        }
        $fichier = $binaire
        $args_ = @()
    }
    elseif ($s.node) {
        $fichier = 'node'
        $args_ = @('src/index.js')
    }
    elseif ($s.python) {
        # Le service IA vit dans son propre environnement virtuel : les modeles
        # de vision qu'il charge ne cohabitent pas avec le Python du systeme.
        $py = Join-Path $chemin 'venv312\Scripts\python.exe'
        if (-not (Test-Path $py)) { $py = 'python' }
        $fichier = $py
        $args_ = @('-m', 'uvicorn', 'app.main:app', '--host', '0.0.0.0', '--port', "$($s.port)")
    }

    # Start-Process refuse une liste d'arguments vide : les binaires Go n'en
    # prennent aucun, il faut donc omettre le parametre plutot que le passer
    # a vide.
    $commun = @{
        FilePath               = $fichier
        WorkingDirectory       = $chemin
        WindowStyle            = 'Hidden'
        RedirectStandardOutput = $sortie
        RedirectStandardError  = $erreur
    }
    if ($args_ -and $args_.Count -gt 0) { $commun.ArgumentList = $args_ }

    # Chaque service lit la variable PORT. On la pose juste avant le
    # lancement, service par service : une valeur globale les ferait tous
    # ecouter sur le meme port, et seul le premier demarre survivrait.
    $portGateway = [Environment]::GetEnvironmentVariable('PORT_GATEWAY', 'Process')
    if ($s.nom -eq 'gateway' -and $portGateway) {
        [Environment]::SetEnvironmentVariable('PORT', $portGateway, 'Process')
    } else {
        [Environment]::SetEnvironmentVariable('PORT', "$($s.port)", 'Process')
    }

    try {
        Start-Process @commun | Out-Null
        Write-Host ("{0,-13} {1}  demarre" -f $s.nom, $s.port) -ForegroundColor Green
    } catch {
        Write-Host ("{0,-13} {1}  ECHEC : {2}" -f $s.nom, $s.port, $_.Exception.Message) -ForegroundColor Red
    }
}

# ── Verification ────────────────────────────────────────────────────────────
Write-Host "`nverification des sondes de sante..." -ForegroundColor Cyan
Start-Sleep -Seconds 5

foreach ($s in $services) {
    try {
        $r = Invoke-WebRequest -Uri "http://localhost:$($s.port)/sante" -UseBasicParsing -TimeoutSec 4
        Write-Host ("  {0,-13} {1}  {2}" -f $s.nom, $s.port, $r.Content) -ForegroundColor Green
    } catch {
        $piste = Join-Path $journaux "$($s.nom).err.log"
        Write-Host ("  {0,-13} {1}  INJOIGNABLE  (voir {2})" -f $s.nom, $s.port, $piste) -ForegroundColor Red
    }
}
