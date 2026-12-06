#!/data/data/com.termux/files/usr/bin/sh
# Start at device boot with the Termux:Boot app. Install:
#   mkdir -p ~/.termux/boot && cp boot-cpm.sh ~/.termux/boot/ && chmod +x ~/.termux/boot/boot-cpm.sh
termux-wake-lock
nohup cpm serve >> "$HOME/.cpm-serve.log" 2>&1 &
