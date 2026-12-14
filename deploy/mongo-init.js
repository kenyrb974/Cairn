// Runs once, when the MongoDB volume is empty: creates the "cairn" user,
// limited to readWrite on the cairn database.
const password = process.env.CAIRN_MONGO_PASSWORD;
if (!password) {
  throw new Error("CAIRN_MONGO_PASSWORD is empty");
}
db.getSiblingDB("cairn").createUser({
  user: "cairn",
  pwd: password,
  roles: [{ role: "readWrite", db: "cairn" }],
});
