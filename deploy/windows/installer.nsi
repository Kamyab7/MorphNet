Unicode true
!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "TextFunc.nsh"
!include "x64.nsh"
!ifndef VERSION
 !error "VERSION required"
!endif
!ifndef PAYLOAD
 !error "PAYLOAD required"
!endif
!ifndef OUTPUT
 !error "OUTPUT required"
!endif
Name "MorphNet ${VERSION}"
Icon "icon.ico"
OutFile "${OUTPUT}"
InstallDir "$PROGRAMFILES64\MorphNet"
RequestExecutionLevel user
ManifestDPIAware true
SetCompressor /SOLID lzma
Var Sid
Var Params
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Function .onInit
 ${IfNot} ${RunningX64}
  MessageBox MB_ICONSTOP "MorphNet requires Windows 11 x64."
  Abort
 ${EndIf}
 SetRegView 64
 InitPluginsDir
 SetOutPath "$PLUGINSDIR"
 File "${PAYLOAD}/morphnet-helper.exe"
 nsExec::ExecToStack '"$PLUGINSDIR\morphnet-helper.exe" --is-elevated'
 Pop $0
 Pop $1
 ${If} $0 != 0
  ; Capture the desktop SID BEFORE requesting alternate admin credentials.
  nsExec::ExecToStack '"$PLUGINSDIR\morphnet-helper.exe" --print-sid'
  Pop $0
  Pop $Sid
  ${TrimNewLines} $Sid $Sid
  ${If} $0 != 0
   MessageBox MB_ICONSTOP "Cannot identify your Windows account."
   Abort
  ${EndIf}
  ClearErrors
  ExecShell "runas" "$EXEPATH" '/SID=$Sid'
  ${If} ${Errors}
   MessageBox MB_ICONSTOP "Administrator approval is required to install the helper service."
   Abort
  ${EndIf}
  Quit
 ${EndIf}
 ${GetParameters} $Params
 ${GetOptions} $Params "/SID=" $Sid
 ${If} $Sid == ""
  ; Direct elevated launch is supported, but normal launch preserves the desktop SID.
  nsExec::ExecToStack '"$PLUGINSDIR\morphnet-helper.exe" --print-sid'
  Pop $0
  Pop $Sid
  ${TrimNewLines} $Sid $Sid
 ${EndIf}
FunctionEnd

Section "Install"
 SetShellVarContext all
 SetOutPath "$PLUGINSDIR\payload"
 File /r "${PAYLOAD}/*"
 nsExec::ExecToStack '"$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\payload\install-windows.ps1" -Action Install -Payload "$PLUGINSDIR\payload" -Sid "$Sid" -Version "${VERSION}"'
 Pop $0
 Pop $1
 ${If} $0 != 0
  DetailPrint "$1"
  MessageBox MB_ICONSTOP "MorphNet installation failed:$\r$\n$1"
  SetErrorLevel 1
  Abort
 ${EndIf}
 SetOutPath "$INSTDIR"
 WriteUninstaller "$INSTDIR\uninstall.exe"
 CreateDirectory "$SMPROGRAMS\MorphNet"
 CreateShortcut "$SMPROGRAMS\MorphNet\MorphNet.lnk" "$INSTDIR\morphnet.exe"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "DisplayName" "MorphNet"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "DisplayVersion" "${VERSION}"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "UninstallString" '"$INSTDIR\uninstall.exe"'
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "DisplayIcon" "$INSTDIR\morphnet.exe"
 WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "NoModify" 1
 WriteRegDWORD HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet" "NoRepair" 1
SectionEnd

Function un.onInit
 SetRegView 64
 nsExec::ExecToStack '"$INSTDIR\morphnet-helper.exe" --is-elevated'
 Pop $0
 Pop $1
 ${If} $0 != 0
  ExecShell "runas" "$INSTDIR\uninstall.exe"
  Quit
 ${EndIf}
FunctionEnd
Section "Uninstall"
 SetShellVarContext all
 nsExec::ExecToStack '"$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$INSTDIR\install-windows.ps1" -Action Remove'
 Pop $0
 Pop $1
 ${If} $0 != 0
  MessageBox MB_ICONSTOP "MorphNet could not clean up networking:$\r$\n$1"
  SetErrorLevel 1
  Abort
 ${EndIf}
 Delete "$SMPROGRAMS\MorphNet\MorphNet.lnk"
 RMDir "$SMPROGRAMS\MorphNet"
 DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\MorphNet"
 DeleteRegKey HKLM "Software\MorphNet"
 RMDir /r "$INSTDIR"
 ; Recovery journals and user profiles are deliberately retained.
SectionEnd
