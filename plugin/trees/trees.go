// Package trees is the plugin that builds a tree from files, for a job that
// submits it.
package trees

import "github.com/zummed/corbie/plugin"

func init() {
	plugin.Register(&plugin.Module{Name: "trees", Page: page, Calls: map[string]*plugin.Call{
		"build": {Options: []string{"files"}, Do: build},
	}})
}

// build reads a tree with the files a script gives over its own, and gives
// what is wrong with it or the tree written out.
func build(job *plugin.Job, first any, opt plugin.Options) (any, error) {
	tree, err := exported(job, first)
	if err != nil {
		return nil, err
	}
	given, err := opt.Map("files")
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for path, value := range given.All() {
		if value == nil {
			files[path] = nil
			continue
		}
		contents, _, err := job.Contents(value)
		if err != nil {
			return nil, plugin.Errorf(plugin.BadInput, "files: %s: %v", path, err)
		}
		if contents == nil {
			contents = []byte{}
		}
		files[path] = contents
	}
	problems, built, err := job.Channel.BuildTree(tree, files)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, problem := range problems {
		list = append(list, plugin.NewOrdered().Set("path", problem.Path).Set("text", problem.Text))
	}
	out := plugin.NewOrdered().Set("problems", list)
	if built != nil {
		out.Set("tree", plugin.StoredBlob(*built))
	}
	return out, nil
}

// exported reads what a job with command: export gave: the tree's prefix,
// its version, and each of its files as a blob.
func exported(job *plugin.Job, first any) (plugin.Tree, error) {
	wrong := plugin.Errorf(plugin.BadInput, "the first argument is the output of a job with command: export: { at, version, files }")
	given, ok := first.(*plugin.Ordered)
	if !ok {
		return plugin.Tree{}, wrong
	}
	tree := plugin.Tree{Files: map[string]*plugin.Blob{}}
	if tree.At, ok = given.Get("at").(string); !ok {
		return plugin.Tree{}, wrong
	}
	tree.Version, _ = given.Get("version").(string)
	tree.File, _ = given.Get("file").(string)
	files, _ := given.Get("files").(*plugin.Ordered)
	for path, value := range files.All() {
		file, ok := value.(*plugin.Blob)
		if !ok {
			return plugin.Tree{}, wrong
		}
		// A file of the tree is a blob of the run's record already.
		ref, err := file.Store(job)
		if err != nil {
			return plugin.Tree{}, err
		}
		tree.Files[path] = plugin.StoredBlob(ref)
	}
	return tree, nil
}

const page = `trees: this plugin builds a tree from files, for a job that submits it.

1. A job with command: export gives a tree's files.
2. A script changes them and calls trees.build.
3. A job with command: submit submits the tree that build gave.

  trees.build(tree, { files })   returns { problems, tree }

tree is the output of a job with command: export: { at, version, files }.

Options:
  files   a map from a file's path to its text, bytes or a blob, or to null for a file
          to remove; the tree's other files stay

Returns:
  problems   what is wrong with each file that has a problem: { path, text }
  tree       with no problem, the tree written out, as a blob: the input.tree of a
             job with command: submit

- build reads the tree in the job's process, as corbie run submit reads a
  directory, under the job's time and memory limits.
- The jobs that export and submit need at: for the tree's prefix, in their
  allow: and in every layer above them.
- The submit is refused when the tree is at another version than the one
  build read. Run the three jobs again.
- A prefix that holds no tree exports no files and an empty version, and a
  submit of a tree built from that makes the tree, which belongs to the
  client that owns the run's tree.
- After a job has submitted a tree, corbie run submit from a directory is
  refused until corbie run export has written the tree's files there.

Errors:
  bad_input   the first argument is no export's output; a path is not one inside the
              tree; or a file to remove is not in the tree

Needs nothing: every job may build a tree. The job that submits it needs at:.

A job allowed at:/home writes every machine of /home, with each allow: there,
so it can do all that the client's ceiling allows. Put it behind an approval.

This flow reads its own tree, adds a file and submits the tree.

    # notes.yaml
    flow: notes
    stages:
      read: { job: { command: export, input: { at: /notes }, allow: [at:/notes] } }
      build: { job: { script: ./build.js, input: { tree: "${stages.read.output}" } } }
      submit:
        job:
          command: submit
          input: { at: /notes, tree: "${stages.build.output.tree}" }
          allow: [at:/notes]
    output: { problems: "${stages.build.output.problems}", missing: "${stages.submit.output.missing}" }

    // build.js
    return trees.build(input.tree, { files: { "hello.txt": "hello" } })

    corbie test notes.yaml
      output: {"missing":[],"problems":[]}
`
