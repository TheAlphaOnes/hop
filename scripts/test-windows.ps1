# Tests hop.exe against a Linux in WSL 2, which this script makes. For a machine
# that is thrown away afterwards, such as one of GitHub.
$ErrorActionPreference = "Stop"
$PSNativeCommandUseErrorActionPreference = $true
$env:WSL_UTF8 = "1"
$env:GOOS = "linux"; $env:CGO_ENABLED = "0"
go build -o hop-linux .
Remove-Item Env:GOOS, Env:CGO_ENABLED

# The list of systems comes from the network, which is not always there.
foreach ($try in 1..5) {
  try { wsl --install --no-launch -d Ubuntu-24.04; break }
  catch { if ($try -eq 5) { throw }; Start-Sleep (15 * $try) }
}
# WSL ends with its last program.
Start-Process -WindowStyle Hidden wsl -ArgumentList "-d Ubuntu-24.04 -u root sleep 3600"
@'
set -eu
apt-get update -q
apt-get install -yq git openssh-server
useradd -m -s /bin/bash worker
install -m 755 hop-linux /usr/local/bin/hop
ssh-keygen -A
mkdir -p /run/sshd
/usr/sbin/sshd -p 2222
cd /home/worker
su worker -c 'hop share --direct --address 127.0.0.1 --name box' >direct
su worker -c 'hop share --address 127.0.0.1 --port 2222 --name box' >ssh
'@ -replace "`r", "" | Set-Content -NoNewline setup.sh
wsl -d Ubuntu-24.04 -u root bash setup.sh
foreach ($via in "direct", "ssh") {
  $text = (wsl -d Ubuntu-24.04 -u root cat /home/worker/$via) -join "`n"
  $code = [regex]::Match($text, "hop_[\w-]+").Value
  Set-Item "Env:HOP_TEST_CODE_$($via.ToUpper())" $code
}
go test -count=1 -v ./e2e/windows
