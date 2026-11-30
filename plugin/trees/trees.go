// Package trees is the plugin that reads the files of a tree a job names,
// and submits the tree.
package trees

import "github.com/zummed/corbie/plugin"

func init() {
	plugin.Register(&plugin.Module{Name: "trees", Page: page, Calls: map[string]*plugin.Call{
		"list": {Do: func(job *plugin.Job, first any, opt plugin.Options) (any, error) {
			prefix, err := plugin.Text(first, "the tree's prefix")
			if err != nil {
				return nil, err
			}
			version, paths, err := job.Channel.Tree(prefix)
			if err != nil {
				return nil, err
			}
			list := []any{}
			for _, path := range paths {
				list = append(list, path)
			}
			return plugin.NewOrdered().Set("version", version).Set("paths", list), nil
		}},
		"read": {Options: []string{"path", "as"}, Do: func(job *plugin.Job, first any, opt plugin.Options) (any, error) {
			prefix, err := plugin.Text(first, "the tree's prefix")
			if err != nil {
				return nil, err
			}
			path, err := opt.Text("path", "")
			if err != nil || path == "" {
				return nil, plugin.Errorf(plugin.BadInput, "path: is the path of a file in the tree, as text")
			}
			form, err := opt.Text("as", "text")
			if err != nil {
				return nil, err
			}
			contents, err := job.Channel.TreeFile(prefix, path)
			if err != nil {
				return nil, err
			}
			return job.As(contents, form, "")
		}},
		"check": {Options: []string{"files"}, Do: func(job *plugin.Job, first any, opt plugin.Options) (any, error) {
			return change(job, first, opt, false)
		}},
		"submit": {Options: []string{"files"}, Do: func(job *plugin.Job, first any, opt plugin.Options) (any, error) {
			return change(job, first, opt, true)
		}},
	}})
}

// change reads a tree with the files a script gives over its own, and
// submits it or gives what is wrong with it.
func change(job *plugin.Job, first any, opt plugin.Options, submit bool) (any, error) {
	prefix, err := plugin.Text(first, "the tree's prefix")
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
	problems, err := job.Channel.ChangeTree(prefix, files, submit)
	if err != nil || submit {
		return nil, err
	}
	list := []any{}
	for _, problem := range problems {
		list = append(list, problem)
	}
	return list, nil
}

const page = `trees: this plugin reads the files of a tree the job names, and submits the tree.

1. The job names a tree in trees:, and its allow: holds at: for the prefix.
2. The controller sends the job the tree's files, as they are then.
3. The script reads them, and submits the tree with the files it changed.
4. When the job ends done, the controller records the tree, as the client
   that owns the job's tree.

  trees.list(prefix)                 returns { version, paths }: the tree's version, and the
                                     path of each of its files
  trees.read(prefix, { path, as })   returns one file, as text by default
  trees.check(prefix, { files })     returns what is wrong with each file that is no machine,
                                     a line for each, with files in the tree
  trees.submit(prefix, { files })    returns nothing: the tree goes with the job's result

prefix is the tree's prefix, such as "/home".

Options:
  path    the path of a file in the tree, such as "rooms/hall.yaml"
  as      the form of the file read: "text", "json", "bytes" or "blob"; default "text"
  files   a map from a file's path to its text, bytes or a blob, or to null for a file
          to remove; the tree's other files stay

- check and submit read the tree in the job's process, as corbie run submit
  reads a directory, under the job's time and memory limits.
- submit records nothing when a file is no machine: it fails with every
  problem.
- A job submits a tree once. The controller refuses the submit, and the job
  fails, when the tree was submitted again after the job was sent.
- A prefix that holds no tree gives no files and an empty version, and a
  submit there makes the tree, which belongs to the client that owns the
  job's tree.
- A tree another client owns is refused when the job is sent.
- After a job has submitted a tree, corbie run submit from a directory is
  refused until corbie run export has written the tree's files there.

Errors:
  bad_input   the job does not name the tree; a path is not one inside the tree; a file
              to remove is not in the tree; the tree has a file that is no machine; or
              the job submitted the tree already
  not_found   the tree holds no file of that path

Needs at: for the tree's prefix, in the job's allow: and in every layer above it.

A job allowed at:/home writes every machine of /home, with each allow: there,
so it can do all that the client's ceiling allows. Put it behind an approval.

This flow reads its own tree, checks a file and adds one.

    # notes.yaml
    flow: notes
    stages:
      add: { job: { script: ./add.js, trees: [/notes], allow: [at:/notes] } }
    output: ${stages.add.output}

    // add.js
    const tree = trees.list("/notes")
    const flow = trees.read("/notes", { path: "notes.yaml" }).includes("flow: notes")
    const wrong = trees.check("/notes", { files: { "notes.yaml": "flow: notes\nstages: 3\n" } })
    trees.submit("/notes", { files: { "hello.txt": "hello" } })
    return { paths: tree.paths, flow, wrong: wrong.length }

    corbie test notes.yaml
      output: {"flow":true,"paths":["add.js","notes.yaml"],"wrong":1}
`
