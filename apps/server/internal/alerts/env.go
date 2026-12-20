package alerts

import (
	"os"
	"strconv"
)

func getenv(key string) string { return os.Getenv(key) }
func parseInt64(v string) (int64, error) { return strconv.ParseInt(v, 10, 64) }
