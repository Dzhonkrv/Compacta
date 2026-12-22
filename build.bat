@echo off
rem Requisitos: Go, Python (pip)
pip download imageio-ffmpeg==0.8.2 --platform win_amd64 --only-binary=:all: --no-deps -d ffmpeg || exit /b 1
python -c "import glob,zipfile,gzip; z=zipfile.ZipFile(glob.glob('ffmpeg/*.whl')[0]); n=[x for x in z.namelist() if x.endswith('.exe')][0]; open('ffmpeg.exe.gz','wb').write(gzip.compress(z.read(n)))" || exit /b 1
go build -trimpath -ldflags "-H windowsgui -s -w" -o Compacta.exe .
