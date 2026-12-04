# VHS tape for Forge AI coding agent demo
# Requirements: vhs, ffmpeg, ttyd
# --demo-speed controls simulation delay multiplier (1.0 = normal, 0.5 = 2x faster, 0 = instant CI execution)
Output docs/demo/demo.gif

Set Shell "bash"
Set FontSize 14
Set Width 1200
Set Height 750
Set Theme "TokyoNight"
Set Padding 16

Type "./bin/forge --demo --demo-speed 0.1 --no-session"
Enter
Sleep 3s
Type "Fix the failing discount test."
Enter
Sleep 1s

# Approve the initial test and show the proposed edit.
Type "y"
Sleep 2s
Type "e"
Sleep 6s

# Approve the edit and the test rerun.
Type "y"
Sleep 2s
Type "y"
Sleep 6s
