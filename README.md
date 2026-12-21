go build . -o glpi-agent-go
./glpi-agent-go enroll --server http://localhost:13000 --enrollment-token=a3e7a4ab44ba6e73adbc4a0f85939258ec01e5b7e4e6b9e0ba399c4b4cc4325e --state-dir="./var"
