package layout

import (
	"maps"
	"testing"
	"testing/fstest"
)

// TestCoreFiles: of the files that open a class, the defining one is its own, however they are named or ordered.
func TestCoreFiles(t *testing.T) {
	got, err := CoreFiles(fstest.MapFS{
		"prelude.rb":            {Data: []byte("require_relative \"prelude/object\"\nrequire_relative \"prelude/exception\"\n")},
		"prelude/array.rb":      {Data: []byte("class Array < Object\nend\nclass Exception\nend\n")},
		"prelude/errno_more.rb": {Data: []byte("module Errno\n  class EPERM < SystemCallError; end\n  class EDOM < SystemCallError; end\nend\n")},
		"prelude/exception.rb":  {Data: []byte("class Exception < Object\nend\nmodule Errno\n  class ENOENT < SystemCallError\n  end\nend\nclass IOError < Exception; end\n")},
		"prelude/abbrev.rb":     {Data: []byte("class Array\nend\nmodule Kernel\nend\nmodule URI\nend\n")},
		"prelude/object.rb":     {Data: []byte("module Kernel\nend\n")},
		"prelude/uri.rb":        {Data: []byte("module URI\n  class File::Stat < Object\n  end\nend\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Array": "prelude/array.rb", "Exception": "prelude/exception.rb", "IOError": "prelude/exception.rb", "Kernel": "prelude/object.rb",
		"Errno": "prelude/exception.rb", "Errno_ENOENT": "prelude/exception.rb", "Errno_EPERM": "prelude/errno_more.rb",
		"Errno_EDOM": "prelude/errno_more.rb", "URI": "prelude/uri.rb", "URI_File_Stat": "prelude/uri.rb",
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}
