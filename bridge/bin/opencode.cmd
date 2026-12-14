@echo off
if "%~1"=="--version" (
    echo phanthy-cpa-bridge 0.1.0
    exit /b 0
)
node "%~dp0..\bridge.mjs"
