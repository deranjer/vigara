CREATE TABLE mcp_deployment_settings (
    singleton boolean PRIMARY KEY CHECK (singleton),
    instructions text NOT NULL CHECK (char_length(instructions) <= 4000)
);
