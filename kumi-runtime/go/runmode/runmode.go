package runmode

import "fmt"

type Mode string

const (
	API    Mode = "api"
	Worker Mode = "worker"
	All    Mode = "all"
)

func Parse(s string) (Mode, error) {
	switch m := Mode(s); m {
	case API, Worker, All:
		return m, nil
	default:
		return "", fmt.Errorf("runmode: invalid RUN_MODE %q, expected api, worker or all", s)
	}
}

func (m Mode) RunsAPI() bool { return m == API || m == All }

func (m Mode) RunsWorker() bool { return m == Worker || m == All }

func (m *Mode) UnmarshalText(b []byte) error {
	parsed, err := Parse(string(b))
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}
