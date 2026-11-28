// book.js: books one thing, and fails for the kind input.fail names.
if (input.fail === input.kind) throw new Error("no " + input.kind + " available")
return { id: input.kind + "-1" }
