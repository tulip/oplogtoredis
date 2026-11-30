package harness

import (
	"context"
	"fmt"
	"log"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// The replica set admin commands below used to go through the legacy mgo
// driver, which speaks OP_QUERY. MongoDB 6.0 removed OP_QUERY, so they now use
// the official driver's RunCommand.

const (
	replSetName    = "test"
	replSetTimeout = 60 * time.Second
	adminDB        = "admin"
)

// connectDirect returns a client talking to exactly one node. It skips replica
// set discovery, which is required before the set has been initiated.
func connectDirect(addr string) *mongo.Client {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(ctx, options.Client().
		ApplyURI("mongodb://"+addr).
		SetDirect(true))
	if err != nil {
		panic("Error creating Mongo client (direct, no repl): " + err.Error())
	}

	return client
}

// runAdminCommand runs a command against the admin database
func runAdminCommand(client *mongo.Client, cmd bson.D) (bson.Raw, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	return client.Database(adminDB).RunCommand(ctx, cmd).DecodeBytes()
}

// replSetMemberDoc builds one entry of a replica set config's members array
func replSetMemberDoc(id int, host string) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "host", Value: host}}
}

// initiateReplSet starts a replica set whose only member is firstHost.
// The config has version 1 afterwards.
func initiateReplSet(client *mongo.Client, firstHost string) error {
	_, err := runAdminCommand(client, bson.D{{Key: "replSetInitiate", Value: bson.D{
		{Key: "_id", Value: replSetName},
		{Key: "version", Value: 1},
		{Key: "members", Value: bson.A{replSetMemberDoc(0, firstHost)}},
	}}})

	return err
}

// waitForPrimary waits until the node reports itself as a writable primary
func waitForPrimary(client *mongo.Client) error {
	return retryUntil(replSetTimeout, "primary election", func() error {
		res, err := runAdminCommand(client, bson.D{{Key: "hello", Value: 1}})
		if err != nil {
			return err
		}

		if primary, ok := res.Lookup("isWritablePrimary").BooleanOK(); !ok || !primary {
			return fmt.Errorf("node is not primary yet")
		}

		return nil
	})
}

// reconfigReplSet sets the replica set config to the given hosts, which get
// _ids 0..n-1 in order. version must be higher than the current config's.
//
// It has to run against the primary, and MongoDB refuses a reconfig while the
// previous one isn't committed yet, so it retries until it is accepted.
func reconfigReplSet(client *mongo.Client, version int, hosts []string) error {
	members := bson.A{}
	for i, host := range hosts {
		members = append(members, replSetMemberDoc(i, host))
	}

	return retryUntil(replSetTimeout, "replSetReconfig", func() error {
		_, err := runAdminCommand(client, bson.D{{Key: "replSetReconfig", Value: bson.D{
			{Key: "_id", Value: replSetName},
			{Key: "version", Value: version},
			{Key: "members", Value: members},
		}}})

		return err
	})
}

// waitUntilReplSetReady waits until the set has one primary and
// memberCount-1 secondaries, and returns the final replSetGetStatus reply
func waitUntilReplSetReady(client *mongo.Client, memberCount int) (bson.Raw, error) {
	var status bson.Raw

	err := retryUntil(replSetTimeout, "replica set to be ready", func() error {
		res, err := runAdminCommand(client, bson.D{{Key: "replSetGetStatus", Value: 1}})
		if err != nil {
			return err
		}

		values, err := res.LookupErr("members")
		if err != nil {
			return err
		}

		elems, err := values.Array().Values()
		if err != nil {
			return err
		}

		primaries, secondaries := 0, 0
		for _, elem := range elems {
			state, _ := elem.Document().Lookup("stateStr").StringValueOK()
			switch state {
			case "PRIMARY":
				primaries++
			case "SECONDARY":
				secondaries++
			}
		}

		if len(elems) != memberCount || primaries != 1 || secondaries != memberCount-1 {
			return fmt.Errorf("have %d members, %d primary, %d secondary", len(elems), primaries, secondaries)
		}

		status = res
		return nil
	})

	return status, err
}

// stepDownPrimary asks the primary to step down and stay out of elections
// for 60 seconds, which is long enough for another node to take over.
func stepDownPrimary(client *mongo.Client) error {
	_, err := runAdminCommand(client, bson.D{
		{Key: "replSetStepDown", Value: 60},
		{Key: "secondaryCatchUpPeriodSecs", Value: 10},
	})

	// Servers before 4.2 closed the connection on stepdown, which is a
	// success from our point of view
	if err != nil && mongo.IsNetworkError(err) {
		return nil
	}

	return err
}

// retryUntil calls fn once a second until it succeeds or the timeout passes
func retryUntil(timeout time.Duration, what string, fn func() error) error {
	var lastErr error

	for start := time.Now(); time.Since(start) < timeout; time.Sleep(time.Second) {
		if lastErr = fn(); lastErr == nil {
			return nil
		}

		log.Printf("Waiting for %s: %s. Will retry in 1 second.", what, lastErr)
	}

	return fmt.Errorf("timed out after %s waiting for %s: %w", timeout, what, lastErr)
}
