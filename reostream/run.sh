#!/bin/sh
set -eu

DATA_DIR="/data"
OPTIONS="${DATA_DIR}/options.json"
CONFIG="${DATA_DIR}/config.toml"
PW_FILE="${DATA_DIR}/.control_pw"

mkdir -p "${DATA_DIR}"

if [ ! -f "${PW_FILE}" ]; then
  head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > "${PW_FILE}"
  chmod 600 "${PW_FILE}"
fi
CONTROL_PW="$(cat "${PW_FILE}")"

if [ -f "${OPTIONS}" ]; then
  CAM_COUNT="$(jq '.cameras | length' "${OPTIONS}")"
  if [ "${CAM_COUNT}" -gt 0 ]; then
    RTSP_PORT="$(jq -r '.rtsp_port // 8561' "${OPTIONS}")"
    ONVIF_USER="$(jq -r '.onvif_username // "onvif"' "${OPTIONS}")"
    ONVIF_PASS="$(jq -r '.onvif_password // ""' "${OPTIONS}")"
    PER_CAM="$(jq -r 'if .per_camera_macvlan == false then "false" else "true" end' "${OPTIONS}")"
    PARENT_IF="$(jq -r '.parent_interface // "auto"' "${OPTIONS}")"
    DISCOVERY="$(jq -r 'if .discovery == false then "false" else "true" end' "${OPTIONS}")"

    {
      echo 'listen = "0.0.0.0:8560"'
      echo ''
      echo '[control]'
      echo 'listen = "0.0.0.0:8562"'
      printf 'password = %s\n' "$(printf '%s' "${CONTROL_PW}" | jq -Rs '.')"
      echo ''
      echo '[rtsp]'
      printf 'listen = "0.0.0.0:%s"\n' "${RTSP_PORT}"
      if [ -n "${ONVIF_PASS}" ]; then
        printf 'username = %s\n' "$(printf '%s' "${ONVIF_USER}" | jq -Rs '.')"
        printf 'password = %s\n' "$(printf '%s' "${ONVIF_PASS}" | jq -Rs '.')"
      fi
      echo ''
      echo '[onvif]'
      echo 'expose_all = true'
      printf 'per_camera_macvlan = %s\n' "${PER_CAM}"
      printf 'parent_interface = %s\n' "$(printf '%s' "${PARENT_IF}" | jq -Rs '.')"
      printf 'discovery = %s\n' "${DISCOVERY}"
      echo 'onvif_port = 8000'
      echo 'rtsp_port = 554'
      echo 'local_onvif_base_port = 8570'
      echo 'dhcp_client = "udhcpc"'
      echo 'dhcp_script = "/usr/local/bin/reostream-dhcp-script"'
      if [ -z "${ONVIF_PASS}" ]; then
        echo 'allow_no_password = true'
      fi

      jq -c '.cameras[]' "${OPTIONS}" | while IFS= read -r cam; do
        C_NAME="$(printf '%s' "${cam}" | jq -r '.name')"
        C_ADDR="$(printf '%s' "${cam}" | jq -r '.address')"
        C_USER="$(printf '%s' "${cam}" | jq -r '.username')"
        C_PASS="$(printf '%s' "${cam}" | jq -r '.password')"
        C_STREAMS="$(printf '%s' "${cam}" | jq -r '.streams // "main,sub"')"
        C_MAC="$(printf '%s' "${cam}" | jq -r '.mac // ""')"
        C_HOLD="$(printf '%s' "${cam}" | jq -r 'if .hold_picture == false then "false" else "true" end')"
        STREAMS_ARR="$(printf '%s' "${C_STREAMS}" | jq -Rc 'split(",") | map(gsub("^\\s+|\\s+$"; "")) | map(select(length > 0))')"

        echo ''
        echo '[[camera]]'
        printf 'name = %s\n' "$(printf '%s' "${C_NAME}" | jq -Rs '.')"
        printf 'address = %s\n' "$(printf '%s' "${C_ADDR}" | jq -Rs '.')"
        printf 'username = %s\n' "$(printf '%s' "${C_USER}" | jq -Rs '.')"
        printf 'password = %s\n' "$(printf '%s' "${C_PASS}" | jq -Rs '.')"
        printf 'streams = %s\n' "${STREAMS_ARR}"
        printf 'rtsp = %s\n' "${STREAMS_ARR}"
        printf 'hold_picture = %s\n' "${C_HOLD}"
        if [ -n "${C_MAC}" ]; then
          printf 'mac = %s\n' "$(printf '%s' "${C_MAC}" | jq -Rs '.')"
        fi
      done
    } > "${CONFIG}.tmp"
    mv "${CONFIG}.tmp" "${CONFIG}"
    chmod 600 "${CONFIG}"
  fi
fi

exec /usr/local/bin/reostream -data "${DATA_DIR}" -ha-ingress
