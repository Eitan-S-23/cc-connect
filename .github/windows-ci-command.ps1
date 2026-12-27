$ErrorActionPreference='Stop'
$Label=$args[0]
$Command=$args[1..($args.Length-1)]
$log=Join-Path $env:GITHUB_WORKSPACE ".cache/evidence/$Label.log"
$program=$Command[0]; $arguments=$Command[1..($Command.Length-1)]
Write-Host "::notice title=${Label}::Starting Windows verification."
& $program @arguments 2>&1 | Tee-Object -FilePath $log | ForEach-Object {
 $_
 $line=[string]$_
 # Publish package outcomes before a later test can stall the full command.
 if ($line -match '^\{.*"Action":"(?:pass|fail)"' -and $line -notmatch '"Test":') {
  try {
   $event=$line | ConvertFrom-Json -ErrorAction Stop
   if ($event.Package) {
    $kind=if ($event.Action -eq 'fail') { 'error' } else { 'notice' }
    $text="$($event.Package): $($event.Action)".Replace('%','%25').Replace("`r",'%0D').Replace("`n",'%0A')
    Write-Host "::${kind} title=${Label}::$text"
   }
  } catch {
   # Non-JSON native output remains in the unmodified evidence log.
  }
 }
}
$code=$LASTEXITCODE
if ($code -ne 0) {
 $lines=Get-Content $log
 $indices=@()
 for ($i=0; $i -lt $lines.Count; $i++) { if ($lines[$i] -match '--- FAIL:|panic:|fatal error:|WARNING: DATA RACE') { $indices+=$i } }
 if ($indices.Count -eq 0) { $indices=@([Math]::Max(0,$lines.Count-100)) }
 foreach ($i in ($indices | Select-Object -First 20)) {
  $start=[Math]::Max(0,$i-15)
  $end=[Math]::Min($lines.Count-1,$i+60)
  $text=($lines[$start..$end]) -join "`n"
  if ($text.Length -gt 14000) { $text=$text.Substring(0,14000) }
  $text=$text.Replace('%','%25').Replace("`r",'%0D').Replace("`n",'%0A')
  Write-Host "::error title=${Label}::$text"
 }
 exit $code
}
