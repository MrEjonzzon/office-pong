package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"

	"github.com/namsral/flag"

	mdb "office-pong/database"
	mw "office-pong/middleware"

	gamews "office-pong/game"

	"github.com/gorilla/handlers"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	_ "github.com/lib/pq" // added import for postgres driver
)

const (
	defaultPort = "8080"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

func main() {
	var (
		port       = flag.String("p", defaultPort, "Server listen port")
		dbHost     = flag.String("dbhost", "localhost", "Postgres host")
		dbPort     = flag.String("dbport", "5432", "Postgres port")
		dbName     = flag.String("dbname", "officepong", "Postgres database name")
		dbUser     = flag.String("dbuser", "postgres", "Postgres user name")
		dbPassword = flag.String("dbpass", "", "Postgres password")
		dbSSLMode  = flag.String("dbsslmode", "", "Postgres sslmode (default: disable for localhost, require otherwise)")
	)
	flag.Parse()

	sslMode := *dbSSLMode
	if sslMode == "" {
		sslMode = "require"
		if *dbHost == "localhost" || *dbHost == "127.0.0.1" {
			sslMode = "disable"
		}
	}
	postgresConnStr := fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s", *dbUser, url.QueryEscape(*dbPassword), *dbHost, *dbPort, *dbName, sslMode)
	fmt.Printf("Connecting to Postgres at %s:%s/%s (sslmode=%s)\n", *dbHost, *dbPort, *dbName, sslMode)

	connStr := postgresConnStr
	db, err := sql.Open("postgres", connStr)
	if err != nil {
		log.Fatalf("error opening connection: %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatalf("error connecting to db: %v", err)
	}

	//TODO: look over this, might be fine if we're doing websocket auth via param instead of header
	// only applies middleware to protected routes, and not the websocket who handles its own auth
	r := mux.NewRouter()
	userProtected := r.PathPrefix("/api").Subrouter()
	userProtected.Use(mw.AuthMiddleware((db)))

	tableProtected := r.PathPrefix("/api/table").Subrouter()
	tableProtected.Use(mw.TableMiddleware())

	if err := mdb.CreateSchema(db); err != nil {
		log.Fatalf("error creating schema: %v", err)
	}

	userProtected.HandleFunc("/v1/users", getUsersHandler(db)).Methods("GET")
	userProtected.HandleFunc("/v1/user/{id}/challenges", getChallengesHandler(db)).Methods("GET")
	userProtected.HandleFunc("/v1/user/{id}/challenge/{id2}", sendChallengeHandler(db)).Methods("POST")

	userProtected.HandleFunc("/v1/challenge/{id}/accept", acceptChallengeHandler(db)).Methods("POST")
	userProtected.HandleFunc("/v1/challenge/{id}/decline", declineChallengeHandler(db)).Methods("POST")

	userProtected.HandleFunc("/v1/game/{id}/result", proposeResultHandler(db)).Methods("POST")
	userProtected.HandleFunc("/v1/game/{id}/result/confirm", gameActionHandler(db, true, mdb.ConfirmResult)).Methods("POST")
	userProtected.HandleFunc("/v1/game/{id}/result/reject", gameActionHandler(db, false, mdb.RejectResult)).Methods("POST")
	userProtected.HandleFunc("/v1/game/{id}/cancel", gameActionHandler(db, true, mdb.CancelGame)).Methods("POST")

	userProtected.HandleFunc("/v1/user/{id}/stats", getUserStatsHandler(db)).Methods("GET")
	userProtected.HandleFunc("/v1/leaderboard", getLeaderboardHandler(db)).Methods("GET")

	// joined from the player's phone (QR code): user auth, and the user comes from the session, not the URL
	userProtected.HandleFunc("/v1/join/{tableSide}", joinTable(db)).Methods("POST")

	tableProtected.HandleFunc("/v1/delta/{tableSide}/up", upTableSideScore()).Methods("POST")
	tableProtected.HandleFunc("/v1/delta/{tableSide}/down", downTableSideScore()).Methods("POST")
	tableProtected.HandleFunc("/v1/hello", tableHello()).Methods("GET")
	// Game-specific websocket endpoint, clients join by game id
	r.HandleFunc("/api/v1/game/{id}/ws", gamews.WSHandler(db)).Methods("GET")

	headersOk := handlers.AllowedHeaders([]string{"X-Requested-With", "Content-Type", "Authorization"})
	originsOk := handlers.AllowedOrigins([]string{"*"})
	methodsOk := handlers.AllowedMethods([]string{
		http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodOptions,
	})

	fmt.Printf("Server running on port http://localhost:%s \n", *port)

	http.Handle("/", r)

	http.ListenAndServe(":"+*port, handlers.CORS(originsOk, headersOk, methodsOk)(r))
}

/* User */
type GetUsersResponseV1 struct {
	Data  []mdb.UserV2 `json:"data"`
	Error error        `json:"error,omitempty"`
}

func (r GetUsersResponseV1) error() error {
	return r.Error
}

func getUsersHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		users, err := mdb.GetUsers(db)
		encodeResponse(w, GetUsersResponseV1{Data: users, Error: err}, http.StatusOK)
	}
}

/* Challenges */
type GetChallengesResponse struct {
	Data  []mdb.Challenge `json:"data"`
	Error error           `json:"error,omitempty"`
}

func (r GetChallengesResponse) error() error {
	return r.Error
}

func getChallengesHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := mux.Vars(r)
		id := params["id"]

		if id == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		challenges, err := mdb.GetChallenges(db, id)
		encodeResponse(w, GetChallengesResponse{Data: challenges, Error: err}, http.StatusOK)
	}
}

type SendChallengeResponse struct {
	Data  string `json:"data"`
	Error error  `json:"error,omitempty"`
}

func (r SendChallengeResponse) error() error {
	return r.Error
}

func sendChallengeHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := mux.Vars(r)
		challenger := params["id"]
		challengee := params["id2"]
		if challenger == "" || challengee == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		// optional body {"bestOf": 1|3|5|7}; no body means a single set
		bestOf := 1
		if r.Body != nil {
			var body struct {
				BestOf int `json:"bestOf"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body.BestOf != 0 {
				bestOf = body.BestOf
			}
		}
		if !gamews.ValidBestOf(bestOf) {
			encodeError(fmt.Errorf("bestOf must be 1, 3, 5 or 7"), w, http.StatusBadRequest)
			return
		}

		id, err := mdb.CreateChallenge(db, challenger, challengee, bestOf)
		encodeResponse(w, SendChallengeResponse{Data: id, Error: err}, http.StatusCreated)
	}
}

type AcceptChallengeResponseV1 struct {
	Data  string `json:"data"`
	Error error  `json:"error,omitempty"`
}

func acceptChallengeHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {

		params := mux.Vars(r)
		id := params["id"]
		if id == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		gameID, err := mdb.AcceptChallenge(db, id)
		if err != nil {
			encodeError(err, w, http.StatusInternalServerError)
			return
		}

		// Create new game hub in memory so clients can connect immediately
		_ = gamews.CreateHub(gameID, db)

		// Respond with the game id
		encodeResponse(w, AcceptChallengeResponseV1{Data: gameID, Error: err}, http.StatusAccepted)
	}
}

func declineChallengeHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {

		params := mux.Vars(r)
		id := params["id"]
		if id == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		err := mdb.DeclineChallenge(db, id)
		if err != nil {
			encodeError(err, w, http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusOK)
	}
}

/* Game results */
func gameActionHandler(db *sql.DB, endsGame bool, action func(db *sql.DB, gameID, userID string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, _ := mw.UserIDFromContext(r.Context())
		gameID := mux.Vars(r)["id"]
		if err := action(db, gameID, uid); err != nil {
			encodeError(err, w, gameErrorStatus(err))
			return
		}
		gamews.RefreshHub(db, gameID)
		if endsGame {
			freeTable(gameID)
		}
		encodeResponse(w, SendChallengeResponse{Data: "ok"}, http.StatusOK)
	}
}

func proposeResultHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, _ := mw.UserIDFromContext(r.Context())
		var body struct {
			WinnerID string `json:"winnerId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.WinnerID == "" {
			encodeError(fmt.Errorf("body must be {\"winnerId\": \"...\"}"), w, http.StatusBadRequest)
			return
		}
		gameID := mux.Vars(r)["id"]
		if err := mdb.ProposeResult(db, gameID, uid, body.WinnerID, ""); err != nil {
			encodeError(err, w, gameErrorStatus(err))
			return
		}
		gamews.RefreshHub(db, gameID)
		encodeResponse(w, SendChallengeResponse{Data: "ok"}, http.StatusOK)
	}
}

func gameErrorStatus(err error) int {
	switch {
	case errors.Is(err, mdb.ErrNotPlayer):
		return http.StatusForbidden
	case errors.Is(err, mdb.ErrWrongState):
		return http.StatusConflict
	case errors.Is(err, mdb.ErrBadWinner):
		return http.StatusBadRequest
	case errors.Is(err, sql.ErrNoRows):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

type GetUserStatsResponse struct {
	Data  *mdb.UserStats `json:"data"`
	Error error          `json:"error,omitempty"`
}

func (r GetUserStatsResponse) error() error {
	return r.Error
}

func getUserStatsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := mux.Vars(r)
		id := params["id"]
		if id == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}
		stats, err := mdb.GetUserStats(db, id)
		if err != nil {
			encodeError(err, w, http.StatusInternalServerError)
			return
		}
		encodeResponse(w, stats, http.StatusOK)
	}
}

type GetLeaderboardResponse struct {
	Data  []mdb.LeaderboardEntry `json:"data"`
	Error error                  `json:"error,omitempty"`
}

func (r GetLeaderboardResponse) error() error {
	return r.Error
}

func getLeaderboardHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := mdb.GetLeaderboard(db)
		if err != nil {
			encodeError(err, w, http.StatusInternalServerError)
			return
		}
		encodeResponse(w, GetLeaderboardResponse{Data: entries}, http.StatusOK)
	}
}

func tableHello() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Println("HELLOOOOOOOOOOOO")
		encodeResponse(w, nil, http.StatusOK)
	}
}

var (
	errBadSide   = errors.New("tableSide must be A or B")
	errSideTaken = errors.New("side already taken")
)

var table = struct {
	sync.Mutex
	sides  map[string]string
	gameID string
}{sides: map[string]string{"A": "", "B": ""}}

func joinSide(side, userID string) error {
	cur, ok := table.sides[side]
	if !ok {
		return errBadSide
	}
	if cur != "" && cur != userID {
		return errSideTaken
	}
	// scan again to remove myself from that side maybe perhaps??
	for s, u := range table.sides {
		if u == userID {
			table.sides[s] = ""
		}
	}
	table.sides[side] = userID
	return nil
}

func joinTable(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := mw.UserIDFromContext(r.Context())
		if !ok || uid == "" {
			encodeError(fmt.Errorf("unauthorized"), w, http.StatusUnauthorized)
			return
		}

		table.Lock()
		defer table.Unlock()

		err := joinSide(mux.Vars(r)["tableSide"], uid)
		if err == errBadSide {
			encodeError(err, w, http.StatusBadRequest)
			return
		}
		if err == errSideTaken {
			encodeError(err, w, http.StatusConflict)
			return
		}

		a, b := table.sides["A"], table.sides["B"]
		if table.gameID == "" && a != "" && b != "" {
			gameID, err := mdb.StartTableGame(db, a, b)
			if err != nil {
				encodeError(err, w, http.StatusInternalServerError)
				return
			}
			_ = gamews.CreateHub(gameID, db)

			table.gameID = gameID
		}

		encodeResponse(w, SendChallengeResponse{Data: table.gameID}, http.StatusOK)
	}
}

func upTableSideScore() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := mux.Vars(r)
		tableSide := params["tableSide"]
		if tableSide == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		table.Lock()
		defer table.Unlock()

		gameID := table.gameID
		if gameID == "" {
			encodeError(fmt.Errorf("could not find game"), w, http.StatusBadRequest)
			return
		}

		me, ok := table.sides[tableSide]
		if !ok || me == "" {
			encodeError(fmt.Errorf("could not find player"), w, http.StatusBadRequest)
			return
		}

		hub, _ := gamews.GetHub(gameID)
		hub.ApplyScoreUpdate(me, 1)
		hub.BroadCast()

	}
}
func downTableSideScore() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		params := mux.Vars(r)
		tableSide := params["tableSide"]
		if tableSide == "" {
			encodeError(fmt.Errorf("invalid request"), w, http.StatusBadRequest)
			return
		}

		table.Lock()
		defer table.Unlock()

		gameID := table.gameID
		if gameID == "" {
			encodeError(fmt.Errorf("could not find game"), w, http.StatusBadRequest)
			return
		}
		me, ok := table.sides[tableSide]
		if !ok || me == "" {
			encodeError(fmt.Errorf("could not find player"), w, http.StatusBadRequest)
			return
		}

		hub, _ := gamews.GetHub(gameID)
		hub.ApplyScoreUpdate(me, -1)
		hub.BroadCast()
	}
}

func freeTable(gameID string) {
	table.Lock()
	defer table.Unlock()
	if table.gameID == gameID {
		table.gameID = ""
		table.sides = map[string]string{"A": "", "B": ""}
	}
}

/* General Shit */
type errorer interface {
	error() error
}

func encodeError(err error, w http.ResponseWriter, status int) {
	fmt.Println("error : ", err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"error": err.Error(),
	})
}

func encodeResponse(w http.ResponseWriter, resp interface{}, status int) error {
	if e, ok := resp.(errorer); ok && e.error() != nil {
		encodeError(e.error(), w, status)
		return nil
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	return json.NewEncoder(w).Encode(resp)
}
