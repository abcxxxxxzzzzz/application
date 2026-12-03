@echo off
chcp 65001 >nul
setlocal EnableDelayedExpansion
REM GameShield 一键打包脚本 (Windows CMD)
REM 用法: build.bat [windows|linux|all]  默认 windows
REM 输出: bin\windows-amd64\, bin\linux-amd64\, 当前平台 bin\

cd /d "%~dp0"
where go >nul 2>&1
if errorlevel 1 (
  if exist "C:\Users\Administrator\WorkBuddy AI\tools_clean_tmp\go\bin\go.exe" (
    set "PATH=C:\Users\Administrator\WorkBuddy AI\tools_clean_tmp\go\bin;%PATH%"
  ) else (
    echo Go not found. Please install Go or add it to PATH.
    exit /b 1
  )
)
set GOPROXY=https://goproxy.cn,direct
set CGO_ENABLED=0
if not exist bin mkdir bin

set TARGET=%1
if "%TARGET%"=="" set TARGET=windows

if /I "%TARGET%"=="windows" goto :build_win
if /I "%TARGET%"=="linux"   goto :build_linux
if /I "%TARGET%"=="all"     goto :build_all
echo usage: build.bat [windows^|linux^|all]
exit /b 1

:build_for
set "OS=%~1"
set "ARCH=%~2"
set "EXT=%~3"
set "OUTDIR=%~4"
if not exist "%OUTDIR%" mkdir "%OUTDIR%"
echo ===^> building %OS%/%ARCH% ...
set "OLDGOOS=%GOOS%"
set "OLDGOARCH=%GOARCH%"
set GOOS=%OS%
set GOARCH=%ARCH%
for %%S in ("console=.\cmd\console" "edge-gateway=.\cmd\edge-gateway" "goshield-demo=.\sdk\goshield\cmd\demo" "shield-sidecar=.\cmd\shield-sidecar") do (
  for /f "tokens=1,2 delims==" %%A in ("%%~S") do (
    echo     building %OUTDIR%\%%A%EXT% ...
    go build -trimpath -ldflags="-s -w" -o "%OUTDIR%\%%A%EXT%" "%%B"
    if errorlevel 1 goto :build_fail
  )
)
set "GOOS=%OLDGOOS%"
set "GOARCH=%OLDGOARCH%"
copy /Y deploy\console.yaml "%OUTDIR%\" >nul 2>&1
copy /Y deploy\edge.yaml "%OUTDIR%\" >nul 2>&1
copy /Y deploy\geoip_cidr.csv "%OUTDIR%\" >nul 2>&1
copy /Y deploy\geoip_city.csv "%OUTDIR%\" >nul 2>&1
exit /b 0

:build_fail
set "GOOS=%OLDGOOS%"
set "GOARCH=%OLDGOARCH%"
echo Build failed for %OS%/%ARCH%.
exit /b 1

:build_current
echo ===^> current platform binaries ^(bin\^) ...
for %%S in ("console=.\cmd\console" "edge-gateway=.\cmd\edge-gateway" "goshield-demo=.\sdk\goshield\cmd\demo" "shield-sidecar=.\cmd\shield-sidecar") do (
  for /f "tokens=1,2 delims==" %%A in ("%%~S") do (
    echo     building bin\%%A.exe ...
    go build -trimpath -ldflags="-s -w" -o "bin\%%A.exe" "%%B"
    if errorlevel 1 exit /b 1
  )
)
copy /Y deploy\console.yaml bin\ >nul 2>&1
copy /Y deploy\edge.yaml bin\ >nul 2>&1
copy /Y deploy\geoip_cidr.csv bin\ >nul 2>&1
copy /Y deploy\geoip_city.csv bin\ >nul 2>&1
exit /b 0

:build_win
call :build_current
if errorlevel 1 exit /b 1
goto :done

:build_linux
call :build_for linux amd64 "" bin\linux-amd64
if errorlevel 1 exit /b 1
goto :done

:build_all
call :build_for windows amd64 .exe bin\windows-amd64
if errorlevel 1 exit /b 1
call :build_for linux amd64 "" bin\linux-amd64
if errorlevel 1 exit /b 1
call :build_current
if errorlevel 1 exit /b 1
goto :done

:done
echo.
echo Build finished. Artifacts under bin\
dir bin
endlocal
