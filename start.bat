@echo off
setlocal
cd /d "%~dp0"
if not exist "bin\postline.exe" (
  echo Postline is not built yet. Run: go build -o bin\postline.exe .
  exit /b 1
)
if not exist "web\dist\index.html" (
  echo Postline's web interface is missing. Run: npm run build
  exit /b 1
)
start "" "http://127.0.0.1:4142"
"bin\postline.exe"
