@echo off
rem Jetons et adresses lus par start.bat. Copie ce fichier en cairn.env.bat :
rem cairn.env.bat est ignore par git, ne le partage jamais.
rem Ne garde que les lignes des sources declarees dans cairn.json.
rem Un signe pourcent dans une valeur doit etre ecrit deux fois.

set "CAIRN_MONGO_URI=mongodb://cairn:CHANGE_MOI@127.0.0.1:27017/cairn?authSource=cairn"

set "CAIRN_PTERO_EU_TOKEN="
set "CAIRN_PELICAN_TOKEN="
set "CAIRN_CXCMS_TOKEN="
set "CAIRN_WHMCS_ID="
set "CAIRN_WHMCS_SECRET="
set "CAIRN_CF_TOKEN="
set "CAIRN_PVE_TOKEN="

rem Alertes (section "alerts" de cairn.json) : ne garde que tes canaux.
set "CAIRN_DISCORD_WEBHOOK="
set "CAIRN_TELEGRAM_TOKEN="
set "CAIRN_SMTP_PASSWORD="

rem Seulement si la console doit ecouter sur le reseau (avec -tls-cert et -tls-key) :
rem set "CAIRN_WEB_PASSWORD="
