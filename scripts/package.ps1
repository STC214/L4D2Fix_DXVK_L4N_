param([switch]$SkipBuild)
$ErrorActionPreference='Stop'
$project=Split-Path -Parent $PSScriptRoot
$portable=Join-Path $project 'L4N_Go_Win32_Portable'
& (Join-Path $PSScriptRoot 'verify-offline-resources.ps1')
$catalog=Get-Content -LiteralPath (Join-Path $project 'cmd/l4nfix/resource_catalog.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$modSeed=Get-Content -LiteralPath (Join-Path $project 'cmd/l4nfix/bundled_skeeto_mods.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$allowedCore=@($catalog.bundled | ForEach-Object {$_.archive.Replace('\','/')})
$allowedMods=@($modSeed.mods | ForEach-Object {$_.archive.Replace('\','/')})
# A user's portable resources may contain caches, backups and arbitrary notes.
# Publish only catalog payloads and the canonical bundled support files.
$allowedSupport=@(
 'VC_redist.x86.exe','VC_redist.x64.exe','启动项指令【四】.txt','验证指令【六】.txt',
 'Font_change/dinput8.dll','Font_change/FontMod.yaml',
 'tools/Everything/es.exe','tools/Everything/everything.exe','tools/Everything/Everything.lng','tools/Everything/README.txt'
)
if(-not $SkipBuild){& (Join-Path $PSScriptRoot 'build.ps1');if($LASTEXITCODE -ne 0){throw 'Build failed'}}
$metadata=& go version -m (Join-Path $portable 'L4N_Go_Win32.exe')
if($LASTEXITCODE -ne 0){throw 'EXE metadata read failed'}
$match=[regex]::Match(($metadata -join "`n"),'main\.buildVersion=(\d{12})')
if(-not $match.Success){throw 'Use build.ps1 to embed the build version first'}
$version=$match.Groups[1].Value
$dist=Join-Path $project 'dist';New-Item -ItemType Directory $dist -Force | Out-Null
$output=Join-Path $dist "L4N_Go_Win32_Portable_$version.zip"
if(Test-Path -LiteralPath $output){throw "Package already exists: $output"}
$tempRoot=Join-Path $project '.gotmp';New-Item -ItemType Directory $tempRoot -Force | Out-Null
$stage=Join-Path $tempRoot ('package-'+[guid]::NewGuid().ToString('N'))
$target=Join-Path $stage 'L4N_Go_Win32_Portable'
New-Item -ItemType Directory $target -Force | Out-Null
$zipTemp=Join-Path $tempRoot ('.package-'+[guid]::NewGuid().ToString('N')+'.zip')
try{
 foreach($name in @('L4N_Go_Win32.exe','L4N_Font_Change.exe','L4D2_Font_Change.exe','Steam_Workshop_Subscribe.exe')){Copy-Item -LiteralPath (Join-Path $portable $name) -Destination $target}
 Copy-Item -LiteralPath (Join-Path $project 'docs/使用教程.md') -Destination (Join-Path $target '使用说明.md')
 foreach($guide in @('手动残留清理与文件结构.md','平台文件结构清理清单.json')){Copy-Item -LiteralPath (Join-Path (Join-Path $project 'docs') $guide) -Destination (Join-Path $target $guide)}
 Copy-Item -LiteralPath (Join-Path $project 'docs/third-party-licenses') -Destination (Join-Path $target 'licenses') -Recurse
 $source=Join-Path $portable 'resources'
 $boundary=[IO.Path]::GetFullPath($source).TrimEnd('\')+'\'
 foreach($relative in ($allowedCore + $allowedMods + $allowedSupport | Sort-Object -Unique)){
  $path=[IO.Path]::GetFullPath((Join-Path $source $relative))
  if(-not $path.StartsWith($boundary,[StringComparison]::OrdinalIgnoreCase)){throw "Unexpected package resource path: $relative"}
  if(-not (Test-Path -LiteralPath $path -PathType Leaf)){
   if($relative -in $allowedCore -or $relative -in $allowedMods){throw "Verified offline resource disappeared: $relative"}
   continue
  }
  $cursor=$path
  while($cursor -and $cursor.Length -ge $boundary.TrimEnd('\').Length){
   if((Get-Item -LiteralPath $cursor -Force).Attributes -band [IO.FileAttributes]::ReparsePoint){throw "Package resource is linked: $relative"}
   $cursor=[IO.Path]::GetDirectoryName($cursor)
  }
  $dest=Join-Path (Join-Path $target 'resources') $relative
  New-Item -ItemType Directory (Split-Path $dest) -Force | Out-Null
  Copy-Item -LiteralPath $path -Destination $dest
 }
 Copy-Item -LiteralPath (Join-Path $project 'cmd/l4nfix/bundled_workshop_index.json') -Destination (Join-Path $target 'resources/workshop-index.json') -Force
 Copy-Item -LiteralPath (Join-Path $project 'cmd/l4nfix/bundled_skeeto_mods.json') -Destination (Join-Path $target 'resources/skeeto-mods.json') -Force
 foreach($folder in @('dxvk','l4n','skeeto','evolved')){New-Item -ItemType Directory (Join-Path $target ('resources/'+$folder)) -Force | Out-Null}
 Add-Type -AssemblyName System.IO.Compression
 Add-Type -AssemblyName System.IO.Compression.FileSystem
 $writer=[IO.Compression.ZipFile]::Open($zipTemp,[IO.Compression.ZipArchiveMode]::Create)
 try{
  foreach($file in Get-ChildItem -LiteralPath $stage -Recurse -File){
   $name=$file.FullName.Substring($stage.Length+1).Replace('\','/')
   [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile($writer,$file.FullName,$name,[IO.Compression.CompressionLevel]::Optimal)
  }
  foreach($folder in @('dxvk','l4n','skeeto','evolved')){[void]$writer.CreateEntry('L4N_Go_Win32_Portable/resources/'+$folder+'/')}
 }finally{$writer.Dispose()}
 # Verify every member against staging hashes before returning an artifact.
 $z=[IO.Compression.ZipFile]::OpenRead($zipTemp)
 $count=0
 try{
  foreach($entry in $z.Entries){if($entry.FullName.EndsWith('/')){continue}
   $local=Join-Path $stage ($entry.FullName.Replace('/',[IO.Path]::DirectorySeparatorChar))
   $stream=$entry.Open();$sha=[Security.Cryptography.SHA256]::Create()
   try{$hash=[BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-','')}finally{$stream.Dispose();$sha.Dispose()}
   if($hash -ne (Get-FileHash -LiteralPath $local -Algorithm SHA256).Hash){throw "ZIP member hash mismatch: $($entry.FullName)"}
   $count++
  }
  if($count -ne @(Get-ChildItem -LiteralPath $stage -Recurse -File).Count){throw 'ZIP file count mismatch'}
 }finally{$z.Dispose()}
 Move-Item -LiteralPath $zipTemp -Destination $output
 & (Join-Path $PSScriptRoot 'prune-packages.ps1') -DistPath $dist -Keep 3
 Write-Output "Package: $output"
 Write-Output "Version: $version"
 Write-Output "Verified files: $count"
 Write-Output "SHA256: $((Get-FileHash -LiteralPath $output -Algorithm SHA256).Hash)"
 Write-Output "Bytes: $((Get-Item -LiteralPath $output).Length)"
}finally{
 if(Test-Path -LiteralPath $zipTemp){Remove-Item -LiteralPath $zipTemp}
 $resolved=[IO.Path]::GetFullPath($stage)
 $boundary=[IO.Path]::GetFullPath($tempRoot).TrimEnd('\')+'\'
 if(-not $resolved.StartsWith($boundary,[StringComparison]::OrdinalIgnoreCase)){throw 'Unexpected packaging temp path'}
 if(Test-Path -LiteralPath $resolved){Remove-Item -LiteralPath $resolved -Recurse -Force}
}
