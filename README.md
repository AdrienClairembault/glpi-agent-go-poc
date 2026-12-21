go build -o glpi-agent-go .
./glpi-agent-go enroll --state-dir=var
./glpi-agent-go run --state-dir=var
