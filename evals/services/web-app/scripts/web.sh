#!/bin/sh
set -eu
. "$LOCALDEV_REPO_DIR/config/web.env"

listener() {
    lsof -nP -t -iTCP:"$PORT" -sTCP:LISTEN
}

status() {
    pid=$(listener) || return 1
    response=$(curl --noproxy '*' -fsS --max-time 2 "http://127.0.0.1:$PORT/_localdev") || return 1
    printf '%s\n' "$response" | grep -F "\"workspace\":\"$LOCALDEV_WORKSPACE_ID\"" | grep -F "\"pid\":$pid,"
}

if [ "$1" = logs ]
then
    tail -n 100 "$LOCALDEV_SERVICE_LOG"
    exit
fi

if [ "$1" = status ]
then
    status
    exit
fi

if [ "$1" = start ]
then
    if listener >/dev/null
    then
        status | grep -F "\"mode\":\"$WEB_TARGET\""
        exit
    fi
    nohup yarn start </dev/null >>"$LOCALDEV_SERVICE_LOG" 2>&1 &
    yarn_pid=$!
    for attempt in $(seq 1 100)
    do
        if status 2>/dev/null
        then
            exit 0
        fi
        if ! kill -0 "$yarn_pid" 2>/dev/null
        then
            break
        fi
        sleep 0.15
    done
    tail -n 20 "$LOCALDEV_SERVICE_LOG" >&2
    exit 1
fi

if [ "$1" = stop ]
then
    pid=$(listener) || exit 0
    if ! status >/dev/null
    then
        echo "Leaving unowned listener on $PORT alone" >&2
        exit 0
    fi
    test "$(listener)" = "$pid"
    kill -TERM "$pid"
    for attempt in $(seq 1 50)
    do
        if ! kill -0 "$pid" 2>/dev/null
        then
            exit 0
        fi
        sleep 0.1
    done
    echo "Web listener $pid did not exit" >&2
    exit 1
fi
exit 2
