@echo off
rem Double-click to open foreman in a maximized Command Prompt window.
rem From an open cmd it runs in that window: foreman.cmd [-dir <folder>] [-fresh]
if not defined FM_MAX (
  echo %cmdcmdline% | findstr /i /c:" /c " >nul && (
    set FM_MAX=1
    start "foreman" /max cmd /c ""%~f0" %*"
    exit /b
  )
)
title foreman
chcp 65001 >nul
"%~dp0foreman.exe" %*
