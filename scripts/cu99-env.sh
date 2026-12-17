# Переменные окружения экрана агента :99. Source-ить в шелле спайка.
export RUN=/run/user/1000/cu99
export DISPLAY=:99
export XDG_RUNTIME_DIR="$RUN"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$RUN/bus"
export AT_SPI_BUS_ADDRESS="unix:path=$RUN/at-spi/bus_99"
export XDG_DATA_DIRS="${AT_SPI2_CORE:?}/share:/run/current-system/sw/share"
