# Draws the foreman icon at every size Windows uses and writes
# assets/icon.png (1024 px) and assets/icon.ico (16-256 px, transparent).
#   powershell -ExecutionPolicy Bypass -File assets\make-icon.ps1
# Then rebuild the exe's resource: go generate (see icon_windows.go).
#
# The design: agents side by side. A pane grid like the app's (a tall pane
# with a > prompt, two stacked beside it) on a blue-to-violet tile. Colours are the Upskale tokens
# (upskaleapp/src/styles/tokens.css). Small sizes are drawn simpler, not
# shrunk, so they stay sharp in the taskbar and title bar.
Add-Type -AssemblyName System.Drawing
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path

function C([string]$hex, [int]$a = 255) {
  $v = [Convert]::ToInt32($hex.TrimStart('#'), 16)
  [System.Drawing.Color]::FromArgb($a, ($v -shr 16) -band 255, ($v -shr 8) -band 255, $v -band 255)
}
$blueTop = C '#4d8bf8'; $blue = C '#2f6fed'   # --color-chart-blue
$ink = C '#2b2d31'; $slate = C '#0f1115'      # --color-ink, --color-slate
$teal = C '#00d2a6'                           # --color-accent
$page = C '#eef0f2'; $pageEdge = C '#cbd2d9'  # --color-canvas, --color-hairline
$white = C '#ffffff'

function RoundRect([float]$x, [float]$y, [float]$w, [float]$h, [float]$r) {
  $p = New-Object System.Drawing.Drawing2D.GraphicsPath
  $d = 2 * $r
  $p.AddArc($x, $y, $d, $d, 180, 90); $p.AddArc($x + $w - $d, $y, $d, $d, 270, 90)
  $p.AddArc($x + $w - $d, $y + $h - $d, $d, $d, 0, 90); $p.AddArc($x, $y + $h - $d, $d, $d, 90, 90)
  $p.CloseFigure(); $p
}

# A "D": square-cornered on the left (rounded by r), a half circle on the right.
function DShape([float]$x, [float]$y, [float]$a, [float]$h, [float]$corner) {
  # (PowerShell names ignore case: the half height can't be called $R beside a radius $r.)
  $p = New-Object System.Drawing.Drawing2D.GraphicsPath
  $half = $h / 2
  $p.AddArc($x, $y, 2 * $corner, 2 * $corner, 180, 90)
  $p.AddLine($x + $corner, $y, $x + $a, $y)
  $p.AddArc($x + $a - $half, $y, 2 * $half, $h, 270, 180)
  $p.AddLine($x + $a, $y + $h, $x + $corner, $y + $h)
  $p.AddArc($x, $y + $h - 2 * $corner, 2 * $corner, 2 * $corner, 90, 90)
  $p.CloseFigure(); $p
}

$violet = C '#8b5cf6'                         # --color-chart-violet
$tealDeep = C '#00b08b'

# The mark: agents side by side. A tile fading from the icon's blue to violet
# holds a pane grid like the app's: one tall pane with a > prompt and a
# cursor, and two stacked panes beside it.
function Draw([int]$size) {
  $bmp = New-Object System.Drawing.Bitmap $size, $size, ([System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.SmoothingMode = 'AntiAlias'; $g.InterpolationMode = 'HighQualityBicubic'
  $g.PixelOffsetMode = 'HighQuality'
  $g.Clear([System.Drawing.Color]::Transparent)
  $k = $size / 1024.0
  $g.ScaleTransform($k, $k)
  $small = $size -le 32

  # The tile: diagonal blue to violet, with a soft light along the top edge.
  $m = if ($small) { 16 } else { 48 }
  $tile = RoundRect $m $m (1024 - 2 * $m) (1024 - 2 * $m) 224
  $grad = New-Object System.Drawing.Drawing2D.LinearGradientBrush (New-Object System.Drawing.PointF $m, $m), (New-Object System.Drawing.PointF (1024 - $m), (1024 - $m)), $blueTop, $violet
  $blend = New-Object System.Drawing.Drawing2D.ColorBlend 3
  $blend.Colors = @($blueTop, $blue, $violet); $blend.Positions = @([single]0, [single]0.45, [single]1)
  $grad.InterpolationColors = $blend
  $g.FillPath($grad, $tile)
  if (-not $small) {
    $shine = RoundRect ($m + 8) ($m + 8) (1024 - 2 * $m - 16) (1024 - 2 * $m - 16) 216
    $g.DrawPath((New-Object System.Drawing.Pen (C '#ffffff' 60), 8), $shine)
  }

  # The panes. Gaps and corners grow at small sizes so they stay distinct.
  $gap = if ($small) { 64 } else { 40 }
  $x0 = 214; $y0 = 244; $w = 596; $h = 536
  $lw = [int](($w - $gap) * 0.52); $rw = $w - $gap - $lw; $rh = [int](($h - $gap) / 2)
  $rad = if ($small) { 70 } else { 54 }
  if (-not $small) { # a soft shadow under the panes
    $g.FillPath((New-Object System.Drawing.SolidBrush (C '#1b2a7a' 55)), (RoundRect ($x0 + 6) ($y0 + 22) $w $h $rad))
  }
  $g.FillPath((New-Object System.Drawing.SolidBrush $white), (RoundRect $x0 $y0 $lw $h $rad))
  $g.FillPath((New-Object System.Drawing.SolidBrush (C '#ffffff' 235)), (RoundRect ($x0 + $lw + $gap) $y0 $rw $rh $rad))
  $g.FillPath((New-Object System.Drawing.SolidBrush (C '#ffffff' 200)), (RoundRect ($x0 + $lw + $gap) ($y0 + $rh + $gap) $rw ($h - $rh - $gap) $rad))

  if ($size -ge 24) {
    # The prompt in the tall pane: a blue chevron and a teal cursor.
    $cx = $x0 + 70; $cy = $y0 + $h / 2
    $pen = New-Object System.Drawing.Pen $blue, $(if ($small) { 70 } else { 52 })
    $pen.StartCap = 'Round'; $pen.EndCap = 'Round'; $pen.LineJoin = 'Round'
    $g.DrawLines($pen, [System.Drawing.PointF[]]@((New-Object System.Drawing.PointF $cx, ($cy - 92)), (New-Object System.Drawing.PointF ($cx + 92), $cy), (New-Object System.Drawing.PointF $cx, ($cy + 92))))
    if (-not $small) {
      $cur = New-Object System.Drawing.Pen $tealDeep, 46
      $cur.StartCap = 'Round'; $cur.EndCap = 'Round'
      $g.DrawLine($cur, ($cx + 128), ($cy + 92), ($cx + 178), ($cy + 92))
      # A line of text in each pane on the right.
      $txt = New-Object System.Drawing.Pen (C '#2f6fed' 120), 30
      $txt.StartCap = 'Round'; $txt.EndCap = 'Round'
      $rx = $x0 + $lw + $gap + 52
      $g.DrawLine($txt, $rx, ($y0 + 80), ($rx + $rw - 130), ($y0 + 80))
      $g.DrawLine($txt, $rx, ($y0 + 140), ($rx + $rw - 190), ($y0 + 140))
      $txt2 = New-Object System.Drawing.Pen (C '#8b5cf6' 120), 30
      $txt2.StartCap = 'Round'; $txt2.EndCap = 'Round'
      $g.DrawLine($txt2, $rx, ($y0 + $rh + $gap + 80), ($rx + $rw - 150), ($y0 + $rh + $gap + 80))
      $g.DrawLine($txt2, $rx, ($y0 + $rh + $gap + 140), ($rx + $rw - 210), ($y0 + $rh + $gap + 140))
    }
  }
  $g.Dispose()
  $bmp
}

function PngBytes($bmp) {
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  , $ms.ToArray()
}

# A classic .ico bitmap entry (32-bit BGRA, bottom-up, empty AND mask):
# what every Windows API reads at small sizes, where PNG entries can garble.
function DibBytes($bmp) {
  $s = $bmp.Width
  $ms = New-Object System.IO.MemoryStream
  $w = New-Object System.IO.BinaryWriter $ms
  $w.Write([UInt32]40); $w.Write([Int32]$s); $w.Write([Int32](2 * $s)); $w.Write([UInt16]1); $w.Write([UInt16]32)
  $w.Write([UInt32]0); $w.Write([UInt32]0); $w.Write([Int32]0); $w.Write([Int32]0); $w.Write([UInt32]0); $w.Write([UInt32]0)
  for ($y = $s - 1; $y -ge 0; $y--) {
    for ($x = 0; $x -lt $s; $x++) {
      $c = $bmp.GetPixel($x, $y)
      $w.Write([byte]$c.B); $w.Write([byte]$c.G); $w.Write([byte]$c.R); $w.Write([byte]$c.A)
    }
  }
  $maskRow = [int]([Math]::Ceiling($s / 32.0) * 4)
  $w.Write((New-Object byte[] ($maskRow * $s)))
  $w.Flush()
  , $ms.ToArray()
}

$big = Draw 1024
$big.Save((Join-Path $here 'icon.png'), [System.Drawing.Imaging.ImageFormat]::Png)

# An .ico of PNG images, one per size.
$sizes = 16, 20, 24, 32, 40, 48, 64, 96, 128, 256
$images = foreach ($s in $sizes) { if ($s -ge 256) { , (PngBytes (Draw $s)) } else { , (DibBytes (Draw $s)) } }
$out = New-Object System.IO.MemoryStream
$w = New-Object System.IO.BinaryWriter $out
$w.Write([UInt16]0); $w.Write([UInt16]1); $w.Write([UInt16]$sizes.Count)
$offset = 6 + 16 * $sizes.Count
for ($i = 0; $i -lt $sizes.Count; $i++) {
  $s = $sizes[$i]; $n = $images[$i].Length
  $w.Write([byte]($s % 256)); $w.Write([byte]($s % 256)); $w.Write([byte]0); $w.Write([byte]0)
  $w.Write([UInt16]1); $w.Write([UInt16]32); $w.Write([UInt32]$n); $w.Write([UInt32]$offset)
  $offset += $n
}
foreach ($img in $images) { $w.Write($img) }
$w.Flush()
[System.IO.File]::WriteAllBytes((Join-Path $here 'icon.ico'), $out.ToArray())
"wrote icon.png and icon.ico ($($sizes -join ', ') px)"

