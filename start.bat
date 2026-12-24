@echo off
rem Cairn : compile et lance la console web sous Windows.
rem   start.bat        console sur tes systemes (lit cairn.json)
rem   start.bat demo   console avec des donnees fictives, sans aucun systeme reel
rem   start.bat compte cree un compte administrateur pour agir depuis la console
rem Variables facultatives : CAIRN_WEB_PORT (8080), CAIRN_REFRESH (15m).
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul
cd /d "%~dp0"
title Cairn

where go >nul 2>nul
if errorlevel 1 goto nogo

if /i "%~1"=="demo" goto demo

if not exist "cairn.json" goto noconfig
if not exist "cairn.env.bat" goto noenv
fc /b "cairn.json" "cairn.example.json" >nul 2>nul
if not errorlevel 1 goto example
call "cairn.env.bat"

if /i "%~1"=="compte" goto account

if not defined CAIRN_WEB_PORT set "CAIRN_WEB_PORT=8080"
if not defined CAIRN_REFRESH set "CAIRN_REFRESH=15m"

echo Compilation de Cairn...
go build -o cairn.exe .\cmd\cairn
if errorlevel 1 goto failed

echo Console : http://127.0.0.1:%CAIRN_WEB_PORT%   (Ctrl+C pour arreter)
echo Pas encore de compte ? Ferme la console et lance : start.bat compte
start "" /min cmd /c "timeout /t 3 /nobreak >nul && start http://127.0.0.1:%CAIRN_WEB_PORT%/"
cairn.exe web -listen 127.0.0.1:%CAIRN_WEB_PORT% -refresh %CAIRN_REFRESH%
if errorlevel 1 goto failed
goto end

:account
echo Compilation de Cairn...
go build -o cairn.exe .\cmd\cairn
if errorlevel 1 goto failed
set "CAIRN_ACCOUNT="
set /p "CAIRN_ACCOUNT=Nom du compte (minuscules, chiffres, . - _) : "
if not defined CAIRN_ACCOUNT goto pause
cairn.exe user add -name "%CAIRN_ACCOUNT%" -roles admin -actor "%USERNAME%"
if errorlevel 1 goto failed
echo.
echo Note ce mot de passe : il ne sera plus affiche. Tu pourras le changer dans la console, Mon compte.
echo Relance start.bat puis connecte-toi.
goto pause

:demo
echo Console de demonstration : http://127.0.0.1:8099   (Ctrl+C pour arreter)
echo Donnees fictives : aucun systeme reel n'est contacte.
echo Espace client : http://127.0.0.1:8098   (alice@example.net ou lea@example.net)
echo Comptes : demo (administrateur), ceo, comptable, staff, technicien
echo Mot de passe de tous les comptes : demo-cairn-2026
set "CAIRN_WEB_DEMO=127.0.0.1:8099"
set "CAIRN_PORTAL_DEMO=127.0.0.1:8098"
start "" /min cmd /c "timeout /t 8 /nobreak >nul && start http://127.0.0.1:8099/"
go test ./internal/web -run TestDemoServe -count=1 -timeout 0 -v
goto end

:nogo
echo Go est introuvable. Installe Go 1.26 ou plus recent : https://go.dev/dl/
goto pause

:noconfig
copy /y "cairn.example.json" "cairn.json" >nul
if not exist "cairn.env.bat" copy /y "cairn.env.example.bat" "cairn.env.bat" >nul
echo Premier lancement : j'ai cree cairn.json et cairn.env.bat a partir des modeles.
echo  1. Dans cairn.json, garde seulement tes sources et mets leurs adresses.
echo  2. Dans cairn.env.bat, mets tes jetons d'API et l'adresse MongoDB.
echo Ces deux fichiers sont ignores par git. Relance ensuite start.bat.
echo Pour voir la console tout de suite avec des donnees fictives : start.bat demo
start "" notepad "cairn.json"
start "" notepad "cairn.env.bat"
goto pause

:noenv
copy /y "cairn.env.example.bat" "cairn.env.bat" >nul
echo J'ai cree cairn.env.bat : mets-y tes jetons d'API et l'adresse MongoDB, puis relance start.bat.
echo Ce fichier est ignore par git.
start "" notepad "cairn.env.bat"
goto pause

:example
echo cairn.json est encore le modele : il decrit 7 sources d'exemple
echo (eu, new, main, old, cf, pve) qui ne sont pas les tiennes.
echo  1. Dans cairn.json, garde seulement tes sources, avec leurs vraies adresses.
echo  2. Dans cairn.env.bat, remplis les jetons de ces sources et CAIRN_MONGO_URI.
echo Puis relance start.bat. Pour voir la console tout de suite : start.bat demo
start "" notepad "cairn.json"
start "" notepad "cairn.env.bat"
goto pause

:failed
echo.
echo Cairn s'est arrete sur une erreur, voir le message ci-dessus.

:pause
pause

:end
endlocal
