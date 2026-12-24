@echo off
rem Jetons et adresses lus par start.bat. Copie ce fichier en cairn.env.bat :
rem cairn.env.bat est ignore par git, ne le partage jamais.
rem Seule l'adresse MongoDB est obligatoire : le reste se regle dans la console
rem (Reglages, Configuration). Les autres lignes servent si tu gardes cairn.json.
rem Un signe pourcent dans une valeur doit etre ecrit deux fois.

set "CAIRN_MONGO_URI=mongodb://cairn:CHANGE_MOI@127.0.0.1:27017/cairn?authSource=cairn"

set "CAIRN_PTERO_EU_TOKEN="
set "CAIRN_PELICAN_TOKEN="
set "CAIRN_CXCMS_TOKEN="
set "CAIRN_WHMCS_ID="
set "CAIRN_WHMCS_SECRET="
set "CAIRN_CF_TOKEN="
set "CAIRN_PVE_TOKEN="

rem Alertes (section "alerts" de cairn.json), seulement pour tes canaux :
rem set "CAIRN_DISCORD_WEBHOOK="
rem set "CAIRN_TELEGRAM_TOKEN="
rem set "CAIRN_SMTP_PASSWORD="

rem Cle client (ptlc_) d'un administrateur, pour redemarrer les serveurs. Plus simple dans
rem la console : Reglages, Configuration, Systemes. Sinon ajoute aussi
rem   "client_token_env": "CAIRN_PTERO_CLIENT_TOKEN"   a la source dans cairn.json :
rem set "CAIRN_PTERO_CLIENT_TOKEN="

rem Sauvegardes (docs\BACKUPS.md), seulement pour les sources declarees
rem (celles de Pterodactyl utilisent la meme cle client) :
rem set "CAIRN_PBS_TOKEN="
rem set "CAIRN_B2_KEY_ID="
rem set "CAIRN_B2_SECRET="
rem Dossiers que la console peut lister, chemins complets separes par un point-virgule :
rem set "CAIRN_BACKUP_DIRS=D:\sauvegardes;Z:\nas"
rem Chemin de la cle JSON du compte de service Google, hors du dossier cairn :
rem set "CAIRN_GDRIVE_KEY=C:\Users\toi\.cairn\gdrive-sa.json"
