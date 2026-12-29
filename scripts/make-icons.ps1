# Generates the placeholder AINote app and tray icons (PNG) under public/icons.
# Vite copies public/ into resources/ on every UI build.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing

$root = Split-Path -Parent $PSScriptRoot
$outDir = Join-Path $root 'public\icons'
New-Item -ItemType Directory -Force -Path $outDir | Out-Null

function New-RoundedRectPath {
    param([single]$X, [single]$Y, [single]$W, [single]$H, [single]$R)
    $path = New-Object System.Drawing.Drawing2D.GraphicsPath
    $d = [single]($R * 2)
    $path.AddArc($X, $Y, $d, $d, 180, 90)
    $path.AddArc($X + $W - $d, $Y, $d, $d, 270, 90)
    $path.AddArc($X + $W - $d, $Y + $H - $d, $d, $d, 0, 90)
    $path.AddArc($X, $Y + $H - $d, $d, $d, 90, 90)
    $path.CloseFigure()
    return $path
}

function New-AINoteIcon {
    param([int]$Size, [string]$Path, [single]$Padding, [single]$FontRatio)

    $bmp = New-Object System.Drawing.Bitmap($Size, $Size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    try {
        $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
        $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
        $g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
        $g.Clear([System.Drawing.Color]::Transparent)

        $pad = [single]($Size * $Padding)
        $rect = New-Object System.Drawing.RectangleF($pad, $pad, [single]($Size - 2 * $pad), [single]($Size - 2 * $pad))
        $radius = [single]($Size * 0.24)
        $shape = New-RoundedRectPath -X $rect.X -Y $rect.Y -W $rect.Width -H $rect.Height -R $radius

        $c1 = [System.Drawing.Color]::FromArgb(255, 20, 184, 166)
        $c2 = [System.Drawing.Color]::FromArgb(255, 79, 70, 229)
        $gradient = New-Object System.Drawing.Drawing2D.LinearGradientBrush($rect, $c1, $c2, [single]55)
        $g.FillPath($gradient, $shape)

        # Subtle top highlight along the rounded square.
        $highlightPen = New-Object System.Drawing.Pen([System.Drawing.Color]::FromArgb(90, 255, 255, 255), [single]([Math]::Max(1, $Size / 64)))
        $g.DrawPath($highlightPen, $shape)

        # Bold "A" glyph.
        $font = New-Object System.Drawing.Font('Segoe UI', [single]($Size * $FontRatio), [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
        $fmt = New-Object System.Drawing.StringFormat
        $fmt.Alignment = [System.Drawing.StringAlignment]::Center
        $fmt.LineAlignment = [System.Drawing.StringAlignment]::Center
        $textRect = New-Object System.Drawing.RectangleF(0, [single]($Size * 0.015), $Size, $Size)
        $ink = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(250, 240, 253, 250))
        $g.DrawString('A', $font, $ink, $textRect, $fmt)

        # Small recording dot in the lower-right corner.
        $dotSize = [single]($Size * 0.17)
        $dotBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255, 254, 240, 138))
        $g.FillEllipse($dotBrush, [single]($Size * 0.68), [single]($Size * 0.68), $dotSize, $dotSize)

        $bmp.Save($Path, [System.Drawing.Imaging.ImageFormat]::Png)

        $gradient.Dispose(); $highlightPen.Dispose(); $font.Dispose(); $fmt.Dispose(); $ink.Dispose(); $dotBrush.Dispose(); $shape.Dispose()
    } finally {
        $g.Dispose()
        $bmp.Dispose()
    }
}

New-AINoteIcon -Size 256 -Path (Join-Path $outDir 'appIcon.png') -Padding 0.04 -FontRatio 0.56
New-AINoteIcon -Size 32 -Path (Join-Path $outDir 'trayIcon.png') -Padding 0.03 -FontRatio 0.62

Write-Host "Generated icons in $outDir"
Get-ChildItem -LiteralPath $outDir | Select-Object Name, Length | Format-Table -AutoSize
