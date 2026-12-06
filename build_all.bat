@echo off
chcp 65001 > nul
title Zapretify Build System

echo ==============================================
echo   Zapretify: Сборка Portable и Installer
echo ==============================================
echo.

cd /d "%~dp0"

:: 1. Compile Go Binary for Windows amd64
echo [1/3] Компиляция Zapretify.exe на Go...
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -trimpath -ldflags="-s -w -H=windowsgui" -o Zapretify.exe .
if %errorlevel% neq 0 (
    echo [ERROR] Ошибка компиляции Go!
    pause
    exit /b 1
)
echo [OK] Zapretify.exe успешно скомпилирован! (Размер: ~8 МБ)
echo.

set APP_VERSION=2.2.2

:: 2. Create Portable ZIP Package
echo [2/3] Создание Portable ZIP архива (без config.json: он создаётся при первом запуске)...
if not exist "dist" mkdir dist
powershell -NoProfile -Command "Compress-Archive -Path 'Zapretify.exe', 'strategies.json', 'bin', 'lists', 'assets' -DestinationPath 'dist\Zapretify-Portable-v%APP_VERSION%.zip' -Force"
if errorlevel 1 exit /b 1
echo [OK] dist\Zapretify-Portable-v%APP_VERSION%.zip создан!
echo.

:: 3. Build Windows Installer (Go + WebView2)
echo [3/3] Сборка инсталлятора Zapretify-Setup...
copy /Y "dist\Zapretify-Portable-v%APP_VERSION%.zip" "cmd\installer\payload.zip" > nul
if errorlevel 1 exit /b 1
go build -trimpath -ldflags="-s -w -H=windowsgui" -o dist\Zapretify-Setup-v%APP_VERSION%.exe .\cmd\installer
if %errorlevel% equ 0 (
    echo [OK] dist\Zapretify-Setup-v%APP_VERSION%.exe успешно создан!
) else (
    echo [NOTE] Ошибка компиляции Go-установщика. Проверка Inno Setup...
    where iscc >nul 2>&1
    if %errorlevel% equ 0 (
        iscc packaging\installer.iss
        if errorlevel 1 exit /b 1
        echo [OK] dist\Zapretify-Setup-v%APP_VERSION%.exe создан через Inno Setup!
    ) else (
        exit /b 1
    )
)

echo.
echo ==============================================
echo   Сборка завершена успешно! Результаты в dist/
echo ==============================================
pause
