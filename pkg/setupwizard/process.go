package setupwizard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func importBeforeStart(executable, workdir string, arguments []string) error {
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return err
	}
	// #nosec G204 -- launch our own running executable with locally selected import flags.
	command := exec.Command(executable, "--service-import")
	command.Stdin = bytes.NewReader(encoded)
	command.Dir = workdir
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	return command.Run()
}

type serviceCommand []string

func (command serviceCommand) run() error {
	_, err := command.output()
	return err
}

func (command serviceCommand) output() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// #nosec G204 -- commands come from the selected local service manager, not file or network input.
	output, err := exec.CommandContext(ctx, command[0], command[1:]...).CombinedOutput()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s %s: %w", command[0], command[1], ctx.Err())
	}
	if err != nil {
		return string(output), fmt.Errorf("%s %s: %w: %s", command[0], command[1], err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}
