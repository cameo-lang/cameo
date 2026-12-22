// Command memory runs a cameo script and prints the memory its process
// holds once the script has ended and the garbage is collected, as
// ruby-mem-benchmark's boot.rb does for a Ruby. README.md has the results.
//
//	go run ./benchmarks/memory [-heap FILE] script.cameo [args...]
package main

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"time"

	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

func main() {
	heap := flag.String("heap", "", "write a profile of the live heap, for go tool pprof, to `file`")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: memory [-heap FILE] script.cameo [args...]")
		os.Exit(2)
	}
	if *heap == "" {
		// The profiler's own records are memory of the process.
		runtime.MemProfileRate = 0
	} else {
		runtime.MemProfileRate = 4096
	}
	if err := run(flag.Arg(0), flag.Args()[1:], *heap); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run boots the script at path and prints one line, RESULT and the
// measurements as name=value.
func run(path string, args []string, heap string) error {
	start := time.Now()
	prog, err := load(path, args)
	if err != nil {
		return err
	}
	if err := prog.Run(); err != nil {
		return err
	}
	boot := time.Since(start)

	// boot.rb collects four times. FreeOSMemory also returns the freed
	// pages, which Go otherwise does in the background over minutes.
	for range 4 {
		debug.FreeOSMemory()
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	fmt.Printf("RESULT rss_kb=%s hwm_kb=%s heap_kb=%d heap_objects=%d boot_ms=%d\n",
		field(status, "VmRSS"), field(status, "VmHWM"), stats.HeapAlloc/1024, stats.HeapObjects, boot.Milliseconds())
	if heap != "" {
		if err := writeProfile(heap); err != nil {
			return err
		}
	}
	runtime.KeepAlive(prog)
	return nil
}

// load reads and checks the script, whose source is not kept here.
func load(path string, args []string) (*cameo.Program, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	prog, err := cameo.LoadFromString(path, string(src), cameoio.DefaultEnv())
	if err != nil {
		return nil, err
	}
	prog.AllowIO("file")
	prog.Args(args)
	return prog, nil
}

// field returns the number of kilobytes a line of /proc/self/status gives.
func field(status []byte, name string) string {
	m := regexp.MustCompile(name + `:\s+(\d+) kB`).FindSubmatch(status)
	if m == nil {
		return "0"
	}
	return string(m[1])
}

func writeProfile(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := pprof.Lookup("heap").WriteTo(f, 0); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
