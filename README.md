# Compacta

Compresor de video para Windows (H.265 / H.264) que busca reducir el peso sin pérdida visible. Interfaz con animación 3D.

## Uso
Abre `Compacta.exe`, elige videos y pulsa **Comprimir**. El resultado se guarda junto al original como `nombre_comprimido.mp4`. Requiere Microsoft Edge WebView2 Runtime.

## Compilar
Con Go y Python instalados, ejecuta `build.bat`.

## Componentes de terceros
- [FFmpeg](https://ffmpeg.org) (compilación GPLv3 incluida en el paquete `imageio-ffmpeg`), se integra en el `.exe` al compilar.
- [three.js](https://threejs.org), licencia MIT (`LICENSE.three.txt`).
- [go-webview2](https://github.com/jchv/go-webview2).
